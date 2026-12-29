package suite

import (
	"bytes"
	"errors"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/hostgit"
)

// The files that the script of [Command] writes below the git folder of the workspace, and
// that [Judge] reads on this machine. The suite's code runs with the workspace mounted
// for writing, so a person must treat each of them as written by the agent.
const (
	// StateFolder is the folder of the files, relative to the workspace.
	StateFolder = ".git/qory-suite"
	statusFile  = StateFolder + "/status"
	// gitError is the file of the standard error of the script's git commands. Judge does
	// not read it: the script prints it only when it exits 71 or 72.
	gitError = StateFolder + "/git-error"
	// maxStatus is the most bytes of the status file that qory reads.
	maxStatus = 256
	// maxGitErrorLines is the most lines of [gitError] that the script prints. It prints
	// them with the shell's read and printf, so the image needs no other program for them.
	// shortcut: one line has no length cap; cap its bytes when a git error line is found
	// that floods the suite's output.
	maxGitErrorLines = 20
)

// faultFile is the fault file that a session leaves in the outbox of the workspace, see
// contracts/harness/v1/fault.schema.json: when qory reads it for the session, the script runs
// no command while it is there.
const faultFile = ".qory/outbox/fault.json"

// HeadMarker is the start of the first line that the script prints to standard output once
// it has cloned HEAD, before the suite's command runs and before anything else reaches
// standard output: HeadMarker and the commit that the suite runs on. The status file has
// the same commit, but the suite's code can write that file, so the marker line is the
// commit that qory trusts, and qory reads only the first line of standard output, see
// [ReadHead].
const HeadMarker = "qory-suite-head "

// The exit statuses of the script before the suite's command ran.
const (
	// ExitNoState is the exit status of a script that could not make [StateFolder] with
	// its file [gitError], or a temporary folder.
	ExitNoState = 70
	// ExitNoClone is the exit status of a script whose clone of the commit failed.
	ExitNoClone = 71
	// ExitNoHead is the exit status of a script whose git could not read HEAD of the
	// workspace.
	ExitNoHead = 72
)

// ExitMergeRed is the exit status of a script whose red suites all ran on qory's merge
// commit, on which the session made no commit. qory sets it as SessionSpec.AfterResultExit, so
// Forager ends the after step succeeded, and qory still judges the suite red, see [End]. The
// script exits 1 for a command that exits 3 itself.
const ExitMergeRed = 3

// script is the shell script of the after step. Its arguments are the full suite's command,
// the commit that the session started at ("" for none), the commit that the run has a suite
// result for ("" for none), qory's merge commit that the session started from ("" for none),
// the protocol name of [scriptGit], and "1" when qory reads the session's fault file ("" when
// it does not), and then six for each [Folder]: its folder, its name, its command, its start
// commit, its tested commit and its merge commit. The commands are arguments, never part of
// the script's text, and so is the script: sh gets it with -c, never from a file that a suite
// can write.
//
// The script clears [StateFolder]. When qory reads the session's fault file and the
// workspace has [faultFile], as a file, a folder or a link, in a .qory and an outbox that are
// folders and no links, as qory reads it, it writes "skipped" to the status file and exits
// 0: the harness stopped on a fault of its setup, and qory ends the run on the file before
// it reads the suite. With an empty command, the working folder has no suite: the script
// reads no HEAD of the workspace and handles it as a skipped one. When git cannot read
// HEAD, or HEAD has no commit but the session started at one, it exits 72. When HEAD is the
// tested commit or the start commit, so the session made no commit, or has no commit and the
// session started at none, it writes "skipped" to the status file and, with no folder, exits
// 0. Otherwise it clones HEAD into a new folder of the container with git, hooks off and no
// hard link, so no file that the agent left untracked or ignored reaches the suite. Before
// any command runs, it notes for each suite whether HEAD is its merge commit: the session
// made no commit.
// Each git of the script starts with [scriptGit]. The read of HEAD keeps its standard
// output, the commit. The clone and the checkout send theirs to /dev/null. Each sends its
// standard error to [gitError]. So no filter, attribute or file name of the commit reaches
// the step's standard output before the marker. When the script exits 71 or 72, it prints
// the first [maxGitErrorLines] lines of [gitError] to standard error after its line, so
// the person sees why git failed; [ReadHead] reads only standard output. The script prints
// the line "qory-suite-head <commit>" to its standard output.
//
// With folders, the image needs setsid: without it the script exits 127 before any
// marker. The script prints the working folder's marker line, "skipped" in place of the
// commit when it runs no command, and then, in each folder in order, with the folder's
// [StateFolder], reads HEAD and prints "qory-suite-head <commit> <name>". Its git looks for no
// repository above the folder, so a folder with no repository is no read of the
// workspace's. So every suite prints one line before any command runs and before any clone,
// see [ReadHeads]. A step whose HEAD of every suite is skipped exits 0.
//
// Then, for each suite that is not skipped, the working folder's first, the script clones
// the commit that its marker line has, right before the command, and checks that commit out,
// so the suite runs on no other commit. A clone that fails, as one whose folder no longer has
// the commit does, prints the line of exit 71 and git's error, and the suite's command does not run: the script goes on with the next
// suite, writes no status file for this one, and exits 71 unless a status that is not 0 came
// first. Otherwise it prints the suite's marker line again, see [ReadOutputs], writes "ran
// <commit>" to the status file, and runs the command in the clone, in a new process group that
// setsid makes, with a home folder and a temporary folder for that suite alone. When the command
// ends, the script kills its process group; a process that left the group can still run on.
// It adds the line "exit <status>" to the status file. It exits 0 when every command exited 0.
// When every status that is not 0 is that of a command on its merge commit, it exits
// [ExitMergeRed]. Else it exits with the first status that is not 0, and 1 in place of 3. The
// script with no folder exits the same way for its one command; before it exits
// ExitMergeRed, it writes the "exit <status>" line too, so the point has the command's
// status. The suites run one after the
// other in one container, so a command can write the files of another suite; the exit status
// is the script's alone.
var script = `cmd=$1; start=$2; tested=$3; merge=$4; proto=$5; fault=$6
shift 6
folders=$(($# / 6))
d=` + StateFolder + `
err=` + gitError + `
top=$PWD
if ! rm -rf "$d" || ! mkdir -m 700 "$d" || ! true >"$err"; then
  echo "qory: could not make the folder $d in the workspace." >&2
  exit 70
fi
if [ -n "$fault" ] && [ -d .qory ] && [ ! -L .qory ] && [ -d .qory/outbox ] && [ ! -L .qory/outbox ] &&
  { [ -e ` + faultFile + ` ] || [ -L ` + faultFile + ` ]; }; then
  echo skipped >"$d/status"
  exit 0
fi
if [ "$folders" -gt 0 ] && ! command -v setsid >/dev/null 2>&1; then
  echo "qory: Add setsid to the image: the full suites of change request folders need it." >&2
  exit 127
fi
reason() {
  n=0
  while [ "$n" -lt ` + strconv.Itoa(maxGitErrorLines) + ` ] && { IFS= read -r line || [ -n "$line" ]; }; do
    printf '%s\n' "$line" >&2
    n=$((n + 1))
  done <"$err"
}
prepare() {
  merged=
  head=$(` + scriptGit(`"$proto"`) + ` rev-parse --verify --quiet 'HEAD^{commit}' 2>"$err")
  st=$?
  if [ "$st" -gt 1 ] || { [ "$st" -eq 1 ] && [ -n "$1" ]; }; then
    echo "qory: git could not read HEAD of $where." >&2
    reason
    exit 72
  fi
  if [ -z "$head" ] || [ "$head" = "$2" ] || [ "$head" = "$1" ]; then
    echo skipped >"$d/status"
    head=
  elif [ "$head" = "$3" ]; then
    merged=1
  fi
}
work=
clone() {
  if [ -z "$work" ]; then
    work=$(mktemp -d) || { echo "qory: could not make a temporary folder." >&2; exit 70; }
  fi
  src=$work/src$1
  if ! ` + scriptGit("file") + ` clone --upload-pack="GIT_ALLOW_PROTOCOL=$proto git-upload-pack" --quiet --no-local --no-hardlinks --no-checkout -- "$PWD" "$src" >/dev/null 2>"$err" ||
    ! ` + scriptGit(`"$proto"`) + ` -C "$src" checkout --quiet --detach "$head" >/dev/null 2>"$err"; then
    echo "qory: could not clone the commit '$head' of $where." >&2
    reason
    return 1
  fi
}
where="the workspace"
if [ -n "$cmd" ]; then
  prepare "$start" "$tested" "$merge"
else
  echo skipped >"$d/status"
  head= merged=
fi
if [ "$folders" -eq 0 ]; then
  if [ -z "$head" ]; then exit 0; fi
  clone "" || exit 71
  echo "` + HeadMarker + `$head" || exit 70
  mkdir "$work/home" && HOME=$work/home && export HOME
  unset GIT_CONFIG_COUNT
  echo "ran $head" >"$d/status" || exit 70
  (cd "$src" && exec sh -c "$cmd")
  st=$?
  if [ "$st" -ne 0 ] && [ -n "$merged" ]; then
    printf 'ran %s\nexit %s\n' "$head" "$st" 2>/dev/null >"$d/status"
    exit ` + strconv.Itoa(ExitMergeRed) + `
  fi
  if [ "$st" -eq ` + strconv.Itoa(ExitMergeRed) + ` ]; then exit 1; fi
  exit $st
fi
any=$head
mark="` + HeadMarker + `${head:-skipped}"
echo "$mark" || exit 70
head_0=$head dir_0=$top where_0=$where cmd_0=$cmd mark_0=$mark merged_0=$merged
GIT_CEILING_DIRECTORIES=$top && export GIT_CEILING_DIRECTORIES
i=0
while [ "$i" -lt "$folders" ]; do
  i=$((i + 1))
  b=$((6 * i - 5))
  eval "fdir=\${$b} where=\${$((b + 1))} fcmd=\${$((b + 2))} fstart=\${$((b + 3))} ftested=\${$((b + 4))} fmerge=\${$((b + 5))}"
  if ! cd "$top" || ! cd "$fdir"; then
    echo "qory: git could not read HEAD of $where." >&2
    exit 72
  fi
  if ! rm -rf "$d" || ! mkdir -m 700 "$d" || ! true >"$err"; then
    echo "qory: could not make the folder $d in $where." >&2
    exit 70
  fi
  prepare "$fstart" "$ftested" "$fmerge"
  any=$any$head
  mark="` + HeadMarker + `${head:-skipped} $where"
  echo "$mark" || exit 70
  eval "head_$i=\$head dir_$i=\$PWD where_$i=\$where cmd_$i=\$fcmd mark_$i=\$mark merged_$i=\$merged"
done
cd "$top" || exit 70
if [ -z "$any" ]; then exit 0; fi
exec 3<&0
final=0
other=
i=0
while [ "$i" -le "$folders" ]; do
  eval "head=\$head_$i fd=\$dir_$i where=\$where_$i c=\$cmd_$i m=\$mark_$i merged=\$merged_$i"
  n=$i
  i=$((i + 1))
  if [ -z "$head" ]; then continue; fi
  if ! cd "$fd" 2>/dev/null; then
    echo "qory: could not clone the commit '$head' of $where." >&2
    if [ "$final" -eq 0 ]; then final=71; fi
    other=1
    continue
  fi
  if ! clone "-$n"; then
    if [ "$final" -eq 0 ]; then final=71; fi
    other=1
    continue
  fi
  sd=$PWD/$d
  if ! echo "$m" || ! mkdir "$work/home-$n" "$work/tmp-$n" || ! echo "ran $head" >"$sd/status"; then
    if [ "$final" -eq 0 ]; then final=70; fi
    other=1
    break
  fi
  (
    unset GIT_CONFIG_COUNT GIT_CEILING_DIRECTORIES
    HOME=$work/home-$n TMPDIR=$work/tmp-$n && export HOME TMPDIR
    cd "$src" && exec setsid sh -c "$c"
  ) 0<&3 3<&- &
  p=$!
  wait "$p"
  st=$?
  kill -s KILL -- "-$p" 2>/dev/null
  printf 'ran %s\nexit %s\n' "$head" "$st" 2>/dev/null >"$sd/status"
  if [ "$st" -ne 0 ] && [ -z "$merged" ]; then other=1; fi
  if [ "$final" -eq 0 ]; then final=$st; fi
done
if [ "$final" -ne 0 ] && [ -z "$other" ]; then exit ` + strconv.Itoa(ExitMergeRed) + `; fi
if [ "$final" -eq ` + strconv.Itoa(ExitMergeRed) + ` ]; then exit 1; fi
exit $final
`

// scriptGit is the start of each git command of [script], which reads the workspace or the
// clone: git with the variables and the -c options of every git of the script, before the
// options and the arguments of the one command, and with GIT_ALLOW_PROTOCOL set to allow,
// a shell word. The script's git reads no global or system configuration, since the agent
// can write the home folder, and has the -c options of [hostgit.Flags]: it runs no hook,
// and reads no replace ref or commit-graph, which could change the commit that the read of
// HEAD returns. A read of an object that a workspace with a promisor remote lacks starts
// git fetch, which runs programs of the workspace's configuration before the marker line,
// and such a program could print a forged one. [hostgit.NoLazyFetch] stops that fetch on a
// git that reads the variable: 2.45.0 and later, and the security releases of 2024-05-14
// of the lines before, 2.39.4, 2.40.2, 2.41.1, 2.42.2, 2.43.4 and 2.44.1. Another git,
// such as 2.39.3 or 2.44.0, does not read it: for that git, GIT_ALLOW_PROTOCOL wins over
// every protocol key of the workspace, and [hostgit.NoFetch] turns off what git fetch runs
// before it checks the protocol. The read of HEAD and the checkout allow only the name of
// [hostgit.NoProtocolName] that [Command] makes for each script. The clone needs the file
// protocol to clone the workspace, so it allows file, and its upload-pack, the git that
// reads the workspace's objects, gets the script's name. On a local transport git drops
// the -c options before it starts upload-pack. The upload-pack of the security releases of
// 2024-05-14, 2.45.1 among them, and of every later git turns the fetch of a missing
// object off, so on an earlier git only that GIT_ALLOW_PROTOCOL keeps upload-pack from a
// fetch. The variables are set for each git alone, so the suite's command has none.
func scriptGit(allow string) string {
	return "GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 " + hostgit.NoLazyFetch + " GIT_ALLOW_PROTOCOL=" + allow +
		" git " + shellWords(slices.Concat(hostgit.Flags(), []string{"-c", "protocol.allow=never"}, hostgit.NoFetch()))
}

// shellWords is words, each in single quotes, separated by spaces.
func shellWords(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// commitID is the form of a commit id: 40 or 64 lower-case hexadecimal digits.
var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// The errors of [Command].
var (
	// ErrBadStart is the error of a start commit that is not a full commit id.
	ErrBadStart = errors.New("the start commit is not a full commit id")
	// ErrBadFolder is the error of a [Folder] whose folder is no path below the workspace, or
	// whose name is not the name of a change request entry.
	ErrBadFolder = errors.New("the folder of a suite is no path below the workspace or has no entry's name")
)

// Folder is the full suite of the folder of a change request entry other than the working
// folder, which the after step runs after the working folder's, see [Command].
type Folder struct {
	// Dir is the folder relative to the workspace, and Name the entry's name.
	Dir, Name string
	// Full is the folder's full suite.
	Full Full
	// Start is the commit the session started at in the folder, "" for none, Tested the
	// commit that the run has the folder's suite result for, "" for none, and Merge qory's
	// merge commit that the session started from in the folder, "" for none.
	Start, Tested, Merge string
}

// entryName is the form of the name of a change request entry: lower-case letters, digits
// and dashes.
var entryName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Command is the command of the session's after step, SessionSpec.After, that runs the
// full suite of full on the commit that HEAD has in the workspace when the session ends,
// unless HEAD is tested, the commit that the run has a suite result for, or "" for none, or
// start, the commit the session started from, or "" for none: a session with no commit.
// merge is qory's merge commit that the session started from, "" for none: a red suite on it
// exits [ExitMergeRed]. A full with no command runs only the folders' suites. With fault, the session's fault file
// is one that qory reads, and the script runs no command when the workspace has it;
// without, a fault file in the workspace changes nothing. folders are the suites of the
// change request folders that run after it, in their order. The script is described at
// [script]; each call makes a new protocol name for it.
// shortcut: tested is not checked for its form, since a value that is no commit id never
// equals HEAD and the suite runs; replace it when a caller passes a value that is not
// from a marker line.
func Command(start, tested, merge string, full Full, fault bool, folders ...Folder) ([]string, error) {
	switch {
	case start != "" && !commitID.MatchString(start), merge != "" && !commitID.MatchString(merge):
		return nil, ErrBadStart
	}
	armed := ""
	if fault {
		armed = "1"
	}
	words := []string{"sh", "-c", script, "sh", full.Command, start, tested, merge, hostgit.NoProtocolName(), armed}
	for _, f := range folders {
		switch {
		case !CleanPath(f.Dir) || !entryName.MatchString(f.Name):
			return nil, ErrBadFolder
		case f.Start != "" && !commitID.MatchString(f.Start), f.Merge != "" && !commitID.MatchString(f.Merge):
			return nil, ErrBadStart
		}
		words = append(words, f.Dir, f.Name, f.Full.Command, f.Start, f.Tested, f.Merge)
	}
	return words, nil
}

// State is how a suite ended. Failed, Timeout and Stopped are red; Skipped is no suite.
type State string

// The states of a suite.
const (
	Passed  State = "passed"
	Failed  State = "failed"
	Timeout State = "timeout"
	Stopped State = "stopped"
	// Skipped is a session whose HEAD is the commit that the run has a suite result for, or
	// the commit that the session started at.
	Skipped State = "skipped"
)

// Red reports whether s counts against the work: Failed, Timeout and Stopped.
func (s State) Red() bool { return s == Failed || s == Timeout || s == Stopped }

// End is how the after step ended, as Forager's session reports it.
type End struct {
	// Succeeded is the step state succeeded with an exit status other than [ExitMergeRed]:
	// the script exited 0. A step that ended succeeded on ExitMergeRed is red.
	Succeeded bool
	// Cancelled is the step state cancelled, and TimedOut its reason timeout, the cap.
	Cancelled, TimedOut bool
	// ExitCode is the script's exit status, or -1 for a step that ended with none.
	ExitCode int
}

// stopped is the state of a suite whose command did not end, or did not start.
func (e End) stopped() State {
	switch {
	case e.TimedOut:
		return Timeout
	case e.Cancelled:
		return Stopped
	}
	return Failed
}

// Outcome is the judgement of one suite.
type Outcome struct {
	State State
	// Commit is the commit the suite ran on, "" when the script did not get to it.
	Commit string
	// Started is whether the script got as far as the command.
	Started bool
	// ExitCode is the script's exit status: the command's, for a command that started.
	ExitCode int
	// Owned is a suite of [JudgeSuites] whose status file is "skipped" while its marker line
	// has a commit: the code of a suite wrote the file. Its State is Failed.
	Owned bool
}

// NotStarted reports whether the suite ended before its command ran: the script failed,
// the step failed, or the cap cut the step before the script wrote "ran". No change to the
// repository's code mends it.
func (o Outcome) NotStarted() bool { return (o.State == Failed || o.State == Timeout) && !o.Started }

// Judge reads the files of the script below workspace, the folder the after step ran in,
// and judges the suite that end describes. A suite is Skipped when the status file is
// "skipped" and the script exited 0; Timeout at the cap, and Stopped when a stop from outside
// cut the step; Failed when the script did not get to the command, or when the command
// exited other than 0; and Passed when the command exited 0. For a step that exited
// [ExitMergeRed], which is red, the exit status is the one of the status file's "exit"
// line when it is not 0: the suite's code can write that file, so it gives only the number.
func Judge(workspace string, end End) Outcome {
	st := readStatus(workspace, ".")
	out := Outcome{Commit: st.commit, Started: st.kind == "ran", ExitCode: end.ExitCode}
	if st.kind == "skipped" && end.Succeeded {
		out.State = Skipped
		return out
	}
	if end.TimedOut || end.Cancelled || !out.Started {
		out.State = end.stopped()
		return out
	}
	if end.ExitCode == ExitMergeRed && st.ended && st.exit != 0 {
		out.ExitCode = st.exit
	}
	return judgeRan(out)
}

// JudgeCommand judges a suite whose command qory itself started on commit, with no script:
// end is how the command ended.
func JudgeCommand(commit string, end End) Outcome {
	out := Outcome{Commit: commit, Started: true, ExitCode: end.ExitCode}
	if end.TimedOut || end.Cancelled {
		out.State = end.stopped()
		return out
	}
	return judgeRan(out)
}

// judgeRan is out, a suite whose command ran with the exit status out.ExitCode, with its
// State: Passed for 0, else Failed.
func judgeRan(out Outcome) Outcome {
	out.State = Failed
	if out.ExitCode == 0 {
		out.State = Passed
	}
	return out
}

// Suite is one suite of [JudgeSuites]: Dir is its folder relative to the workspace, "." for
// the workspace.
type Suite struct {
	Dir string
}

// JudgeSuites judges the suites of an after step that runs folders, see [Command]: suites
// in the order of the script, the workspace's first, heads the marker lines that
// [ReadHeads] read for them, and end how the step ended. The marker lines come before any
// suite's code runs, so they decide which suite ran: a suite whose line is "skipped" is
// Skipped, and one with no line did not start. A suite whose line has a commit and whose
// status file is "skipped" is Failed and Owned.
//
// Every suite's code can write every status file, so the exit status in the "exit" line of
// a suite's status file is only the word of the suites' code, and the step's end is the
// fact. With a step that succeeded every command exited 0. At the cap or at a stop, the last
// suite with "ran" in its status file, and each with no "exit" line, is Timeout or Stopped.
// Once every suite has its marker line, a suite with a commit and no status file, in a step
// that ended with no cap and no stop, did not start: the script could not clone its commit,
// so it is Failed with [ExitNoClone]. When the step did not succeed and no suite is red,
// every suite that is not Skipped is red as the step ended, and every suite when all are
// Skipped. So a status file cannot turn a red step green. A suite's code can still change
// the result of another folder's suite, as it can change the result of the suite it belongs
// to: the review of the diff guards against that.
func JudgeSuites(workspace string, suites []Suite, heads []Head, end End) []Outcome {
	outs := make([]Outcome, len(suites))
	// marked is whether every suite has its marker line: the script got to the commands.
	marked := len(heads) == len(suites) && !slices.ContainsFunc(heads, func(h Head) bool { return h.Commit == "" && !h.Skipped })
	last := -1
	states := make([]status, len(suites))
	for i, s := range suites {
		states[i] = readStatus(workspace, s.Dir)
		if i < len(heads) && heads[i].Commit != "" && states[i].kind == "ran" {
			last = i
		}
	}
	for i := range suites {
		var h Head
		if i < len(heads) {
			h = heads[i]
		}
		st := states[i]
		out := Outcome{Commit: st.commit, ExitCode: end.ExitCode}
		switch {
		case h.Skipped:
			out.State = Skipped
		case marked && st.kind == "" && !end.TimedOut && !end.Cancelled:
			out.State, out.ExitCode = Failed, ExitNoClone
		case h.Commit == "" || st.kind == "":
			out.State = end.stopped()
		case st.kind == "skipped":
			out.State, out.Owned = Failed, true
		default:
			out.Started = true
			switch {
			case end.Succeeded:
				out.ExitCode = 0
			case st.ended:
				out.ExitCode = st.exit
			}
			if (end.TimedOut || end.Cancelled) && (i == last || !st.ended) {
				out.State = end.stopped()
				break
			}
			out = judgeRan(out)
		}
		outs[i] = out
	}
	if end.Succeeded || slices.ContainsFunc(outs, func(o Outcome) bool { return o.State.Red() }) {
		return outs
	}
	all := !slices.ContainsFunc(outs, func(o Outcome) bool { return o.State != Skipped })
	for i := range outs {
		if all || outs[i].State != Skipped {
			outs[i].State, outs[i].ExitCode = end.stopped(), end.ExitCode
		}
	}
	return outs
}

// status is what the status file of a suite has: kind, "ran" or "skipped", "" for a file
// that is missing or has another form; commit, the commit after "ran"; and for a file
// with a second line "exit <status>", ended and exit.
type status struct {
	kind, commit string
	ended        bool
	exit         int
}

// exitLine is the form of the second line of a status file: "exit" and a status of 0 to 255.
var exitLine = regexp.MustCompile(`^exit (0|[1-9][0-9]{0,2})$`)

// readStatus is the status file of the suite in dir below workspace.
func readStatus(workspace, dir string) status {
	first, rest, _ := bytes.Cut(ReadBelow(workspace, path.Join(dir, statusFile), maxStatus), []byte("\n"))
	word, commit, _ := strings.Cut(string(first), " ")
	var st status
	switch {
	case word == "skipped" && commit == "":
		st.kind = "skipped"
	case word == "ran" && commitID.MatchString(commit):
		st.kind, st.commit = "ran", commit
		second, _, _ := bytes.Cut(rest, []byte("\n"))
		if m := exitLine.FindStringSubmatch(string(second)); m != nil {
			st.exit, _ = strconv.Atoi(m[1])
			st.ended = st.exit <= 255
		}
	}
	return st
}

// Clear removes [StateFolder] below workspace, without following a link out of it.
func Clear(workspace string) error { return ClearIn(workspace, ".") }

// ClearIn removes [StateFolder] of the folder dir below workspace, without following a link
// out of workspace: a link at dir that leads out of it is not followed.
func ClearIn(workspace, dir string) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer root.Close()
	return root.RemoveAll(path.Join(dir, StateFolder))
}
