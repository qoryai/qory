# Tests, checks and hooks of a run

## The full suite

qory runs the repository's full test suite after a session, in a step of kind `after`, and
posts a verdict for a suite that did not pass. The step is outside the session: its events
have no session. In a session that pushes, it runs after qory committed what the agent left and
merged the base, and before the push, so the suite runs on the commit that is pushed. A session runs the suite when the run documents
have `full_suite` true in `type_settings`, the run has a wall, the run may write, and the
checkout's `qory.yaml` or `harness.yaml` sets `commands.test`. A session of such a run runs none
when HEAD is the commit that the run has a suite result for, or the session's start commit: a
session that makes no commit runs no suite. The start commit is HEAD before qory's own commits
since the session before: before the merge of the base before session 1, and as the session
before ends, before its push step commits what the agent left and merges the base, and before
the merge after a review join. A [reading
session](run-reviews.md#a-reading-session-in-a-run-that-writes) does not change it: the session after it has
the start commit of the reading session. A session that starts at such a commit of qory and makes none
runs the suite on it, and its result is kept as any suite's. When that commit is qory's merge
of the base, a red suite makes the script exit 3, and Forager ends the after step `succeeded`
on 3, so the step is not shown as failed. qory still counts the suite red: it reads the exit
status of the step, never the status file. A command that exits 3 itself makes the script exit
1.

**Command.** The repository sets its commands in the `commands` section at the top of its
`qory.yaml` or `harness.yaml`, beside `worktree`, `git` and `env`:

```yaml
commands:
  install: pnpm install --frozen-lockfile
  test: pnpm test
```

Each value is one shell line, which qory runs as written. The suite's command is `<install> &&
<fetch> && <test>`, without `<install>` when `install` is not set. `<fetch>` is each `fetch`
command of the composed modules, in compose order, joined by `&&`, and absent when no module
declares one (contracts/harness/v1/README.md, §The module manifest). A checkout whose file sets
no `test` runs no suite. Only the checkout root's file sets `commands`; the user's file and an
ancestor's are not read for it. qory reads the file of the commit that the run starts at, once,
before session 1, so a change that a session commits counts from the next run. The suite writes
no result file that qory reads: it passes when its command exits 0. A command that the shell
cannot run fails with the shell's error in its output.

**The suites of change request folders.** A run whose documents list change requests in
folders other than the working folder also runs the full suite of each such folder whose
`qory.yaml` or `harness.yaml`, at the folder's start commit, sets `commands.test`, read as the
working folder's file is. A folder's suite runs no `fetch` command: the composed harness is the
working folder's. A folder with no `test` runs no suite. A folder with no `.git`
folder is red for that folder: its suite does not run, and its point is `The full suite of
<name> did not start: its folder has no .git folder.` The other suites still run. When the
working folder's file sets no `test`, the working folder runs no suite, its marker line is
`skipped`, and the folders' suites still run.

- **One script.** The after step runs the suites one after the other, the working folder's
  first, then the folders' in the order of the run's documents. The image also needs
  `setsid`: without it the script prints `qory: Add setsid to the image: the full suites of
  change request folders need it.` and exits 127. Before any suite's command runs, the
  script does steps 1 to 3 below in each folder, with the folder's `.git/qory-suite`, and prints one
  marker line per suite: `qory-suite-head <commit>` for the working folder as line 1, and
  `qory-suite-head <commit> <name>` for each folder after it. A suite at its tested commit or
  at its start commit prints `skipped` in place of the commit and runs no command. A folder's
  git looks for no repository above the folder. A folder whose HEAD git cannot read stops the
  script with 72 before any command runs, and its line names the folder: `qory: git could not
  read HEAD of <name>.`
- **Commands.** Each suite that is not skipped then, in turn, clones the commit of its marker
  line, as step 4 does, right before its command. A clone that fails prints `qory: could not
  clone the commit '<commit>' of <name>.`, and that suite's command does not run; the next
  suite still runs, and the script exits 71 unless a command exited with another status
  first. Otherwise the suite prints its marker line again, writes `ran <commit>` to its status
  file, and runs its command in its clone, with a home folder and a temporary folder for that
  suite alone, in a new process group that `setsid` makes. When the command ends, the script
  kills that process group; a process that left the group can still run on. Then it adds the
  line `exit <status>` to the status file. The script exits 0
  when every command exited 0, and 3 when each command that exited other than 0 ran on its
  folder's merge of the base, on which the session made no commit. Else it exits with the first
  status that is not 0, the working folder's first, and 1 in place of 3.
- **Judgement.** qory reads exactly as many lines as there are suites, each the marker line
  of the suite at that place; it stops at the first line that is not, and a suite after it
  did not start. A marker line that a command prints comes after them and does not count. A
  suite whose line is `skipped` is skipped. Each suite is judged from its status file; a suite with its marker line and no status file did not start, since its
  clone failed. The suites run in one container, so a suite's code can write the files of
  another suite: when the step's exit status is not 0 and no suite is red, every suite that
  ran is red, so the status files cannot turn a red step green. A suite's code can change the
  result of another folder's suite, as it can change the result of its suite: the review of
  the diff guards against that. A suite that reads green in a step that did not exit 0 is not
  the tested commit of its folder, so the next session runs it again.
- **Limit.** The after step's limit is the suite's limit times the suites that run. At the
  limit, the suite whose command ran is `timeout`, each before it is judged from its files, and
  each after it did not start.
- **Results.** Each folder's result is `review/suite-<n>-<name>.json`, in the form of the
  working folder's, with the part of the step's output from the folder's marker line to the
  next suite's. qory prints a line for each folder's suite, such as `the full suite of <name>
  failed on <commit>`.
- **Verdict.** A red folder's suite adds one `run_again` point with the folder's name, such as
  `The full suite of <name> failed: its command exited with status 1.`, after the working
  folder's point, as many as the verdict has room for in its 20 points. A folder's point
  that repeats the working folder's cause, a suite that did not start or that a stop cut,
  is left out.
  A suite's point names only the hosts that the proxy refused while its command ran, from
  its marker line before the command to the next suite's; a suite with no such line names
  none. When the script stopped in a folder before any command ran, the working folder's
  point names that folder, such as `The full suite did not start: git could not read HEAD
  of <name>.`
- **Finding.** The work item keeps one finding of the suite for each target and stage. It is
  red when any suite is red, a skipped suite counting as its result before; its point is the
  first red suite's, and its problem has the point of every red suite, so it names each red
  folder.

**Access.** A workflow with `write` or `write-no-push` access runs the suite. A run that only
reads the checkout runs none.

**Where it runs.** Once the agent's container and the setup container are removed, Forager starts a new container of the run's
image with the workspace mounted for writing, on the run's network, with the run's
egress policy, none of the run's variables and no route to qory. When Forager cannot remove
that container, qory pushes nothing, and the run fails. The container runs a script of qory:

1. It deletes `.git/qory-suite` in the workspace and makes it again, with an empty file
   `git-error` in it. When it cannot, it exits 70. When qory reads a fault file for the
   session and the harness has left `.qory/outbox/fault.json`, as a file, a folder or a link,
   in a `.qory` and an outbox that are folders and not links, the suite command does not
   run: the script writes `skipped` to `.git/qory-suite/status` and exits 0 (see [A fault file of the harness](run-push.md#a-fault-file-of-the-harness)). In a run
   where qory reads no fault file, the file changes nothing for the suite.
2. When git cannot read HEAD, or HEAD has no commit but the session started at one, it prints
   `qory: git could not read HEAD of the workspace.` and git's error, then exits 72.
3. When HEAD is the tested commit or the start commit (or has no commit and the session
   started at none), it writes `skipped` to `.git/qory-suite/status`
   and exits 0. The tested commit is the commit of the marker line of the run's last suite,
   when that suite has a suite result file, and no commit otherwise. The suite is `skipped`:
   it runs no command, qory posts no verdict and no finding, only the base of a run
   that sends one (see [The findings of a run](run-reviews.md#the-findings-of-a-run)), and prints
   `the full suite did not run: the run has a suite result for the commit of HEAD`, or, when HEAD is the start commit
   and not the tested commit, `the full suite did not run: HEAD has no new commit`. A
   folder's suite prints `the full suite of <name> did not run: its HEAD has no new commit`.
   qory counts a `skipped` status only when HEAD, as qory reads it after the session, is the
   tested commit or the start commit, or has no commit. Any other `skipped` was
   written by the suite's own command, which the script cannot stop: qory takes the suite
   as one that did not start, prints `The full suite's command wrote its status to
   .git/qory-suite, so qory could not trust the suite's result.` and posts the verdict of a
   red suite with the point `The agents' tests changed the full suite's result, so Qory
   can't trust it.` and the fix `Run another round to have them fix it.`
4. Otherwise it runs `git clone --no-local --no-hardlinks --no-checkout` of the workspace
   into a new folder of the container, then checks out HEAD there. The clone does not copy
   the workspace's `.git/config`. The script runs each of its git commands, the read of
   HEAD, the clone and the checkout, with `GIT_CONFIG_GLOBAL=/dev/null` and
   `GIT_CONFIG_NOSYSTEM=1`, so no global or system configuration, such as a filter in the
   home folder, runs, and with `-c core.hooksPath=/dev/null`, so no hook runs, and with
   `-c core.useReplaceRefs=false` and `-c core.commitGraph=false`, so no replace ref or
   commit-graph changes the commit that the read of HEAD returns. Each has
   `GIT_NO_LAZY_FETCH=1`, `-c protocol.allow=never` and the settings that turn off what a
   fetch runs, so a read of an object that the workspace lacks fetches nothing from a
   promisor remote and runs no program of the workspace's configuration before the line
   `qory-suite-head`. The read of HEAD and the checkout set `GIT_ALLOW_PROTOCOL` to a
   protocol name that the script gets at random, which no git has, so a git that does not
   read `GIT_NO_LAZY_FETCH` fetches nothing either. Git 2.45.0 and later read the variable,
   and so do git's security releases of 2024-05-14 of the lines before: 2.39.4, 2.40.2,
   2.41.1, 2.42.2, 2.43.4 and 2.44.1. Another git, such as 2.44.0, does not. The clone sets
   `GIT_ALLOW_PROTOCOL=file`, since it clones the workspace by its path, and its
   `git-upload-pack`, which reads the workspace's objects, gets the random name. The script
   keeps the standard output of the read of HEAD, the commit, and the clone and the checkout
   send theirs to `/dev/null`. Each sends its standard error to `.git/qory-suite/git-error`.
   So no file name or attribute of the commit reaches the step's standard output. A failure
   prints `qory: could not clone the commit '<commit>' of the workspace.` and git's error,
   then exits 71.

   On exit 71 or 72, the script prints the first 20 lines of `.git/qory-suite/git-error` to
   standard error after its line, so you see why git failed in the suite's output. Nothing
   follows on standard output, so a marker in git's error does not count.
5. It prints the line `qory-suite-head <commit>` to its standard output, writes `ran <commit>` to the status file, and runs `sh -c <command>`
   in the clone with a home folder that the command can write, and with `GIT_CONFIG_COUNT`
   unset, so the command's git has no limit on its transports. A file that the agent left
   untracked or ignored in the workspace is not in the clone.
6. It exits with the command's exit status, and 1 when that status is 3. When HEAD is qory's
   merge of the base that the session started from, or that qory made after a session with no
   commit, it writes
   `exit <status>` to the status file and exits 3 for any status but 0. qory takes the
   suite as red from the exit status 3, and shows the status of that line.

The image needs `sh`, `git` 2.32 or later and `mktemp`. The command is an argument of the
script, not part of its text, and the script is an argument of `sh -c`, so sh reads it from no
file that the suite can write. The suite's code runs with the workspace
mounted for writing, so it can write the files of `.git/qory-suite`, or move HEAD or a ref in the
workspace. qory reads the files with a read that stays below the workspace, and removes the folder
before the copy step and the step of kind `push`. The status file can have a commit that the suite
ran on, written by the suite's code, so a review session trusts the marker line instead:
the script prints it before the command runs and before anything else reaches standard
output. qory reads only the `dev.qory.run.log` events of the after step whose `stream` is
`stdout` in `events.jsonl`, and takes the commit from the first line of them, when that line is
`qory-suite-head ` and a full commit id. A marker on standard error, or on any later line,
does not count. A run whose events are not in the run's folder has no marker, and a review
session after it does not start.

**Limit.** A suite may take 60 minutes, and the after step that runs the suites of change
request folders too takes that limit for each suite, see [The suites of change request
folders](#the-full-suite). A repository sets another limit in `qory.yaml`, in
`harness.extensions.software-factory.command_limits_minutes.full_suite`, a whole number from 1 to
60; qory reads it from the harness composed at `target_version`, so a commit on the work item's
branch does not change it. Any other value is read as 60. The limit is the time limit of the
after step, which includes starting the step. The session's time limit counts from the agent's
start and does not cover the after step (see [Time limits](run-settings.md#time-limits)), so a run can last that
limit plus the suite's limit, after the steps before the agent's start. A step past the limit is cut. When the
script had written `ran <commit>`, the suite ends `timeout` and is red. When it had not, for
example because a clone hung, the command never started, and the suite did not start.

**State.** The suite is `failed` when the script ends before the command ran, and when the
command exits other than 0. With exit status 0 the suite is `passed`.
`timeout` is a step that the limit cut. A `timeout` before the command started counts as a
suite that did not start; a `timeout` after the command started is red. A step that a stop of
`qory run` cut is `stopped`.

**After the session.** When the session succeeded and the suite ended, qory prints one
line: `the full suite passed on <short commit>`, `the full suite failed on <short commit>`, or
`the full suite timed out on <short commit>`. When the session made no commit on qory's merge
of the base, and no folder's suite ran on a commit of the session, it prints `The checks ran on
the merge of <base>, because the session made no commit: all passed.` in place of the first, or
`…: some failed.` in place of the second when any suite is red. For a suite that did not start
or run it prints the cause alone, in the point's words or, when "qory run: " and the point's text would
pass 100 characters, in fewer words with the same cause. A launch cause with a fix prints the fix on
the first line and the cause on the next. A `passed` suite posts no verdict, and the agent's verdict
stands. A suite that did not pass makes qory post a verdict through the run API. That
verdict never has the agent's `stage`, which comes only with `passed`.

This section is for a run with no findings. A run with findings posts the finding `suite`,
then the verdict from the findings; the table below holds for it only over `escalate`, and
a cause the agent cannot fix ends it as below.

A red suite, whose command ran (`failed` or `timeout`), whose command wrote the status file,
or whose step reached its limit before the script wrote `ran <commit>`:

| The agent's newest verdict in this run | What qory posts |
|---|---|
| none, or `passed` | `changes-requested` with one point |
| `changes-requested` or `escalate` | nothing: the verdict stands, since the next run's after step runs the suite again |
| another kind, which only a later version of the verdict format has, with up to 19 points | `escalate` with the agent's points and `track`, and that point added |
| another kind with 20 points | nothing: the verdict stands, and qory prints `the verdict of the agent has 20 points already, so qory adds none for the full suite` |

A suite that did not start or did not run, with a cause the agent cannot fix: the after step
could not run or the script ended before the command (exit 70, 71, 72 or another status, or -1),
the session's folder has no `.git` folder, qory could not read the start commit, or the session succeeded and its after step did not run. Whatever the agent's verdict, qory posts nothing for it, and the run
ends as after a fault file of the harness, with the suite's line as the reason (see [A fault
file of the harness](run-push.md#a-fault-file-of-the-harness)). So does a run in which any suite of a
change request folder has such a cause.

A session that left a fault file in the outbox gets no after step, no suite line and no suite
verdict (see [A fault file of the harness](run-push.md#a-fault-file-of-the-harness)).

An `escalate` has no `go_back` point: in each `escalate` that qory posts with the agent's
points, a `go_back` point has the action `run_again`, with its `text` and `fix`. A point
with an action that the verdict format does not define stays as it is.

A session that did not succeed posts nothing for a cause found at the launch.

A red suite does not end the run `failed` and does not change its exit status. In a run whose
documents set `shared_run`, qory sends the next-session request once the verdict is posted and
the push step passed (see [A run of several sessions](run-code.md#a-run-of-several-sessions)); otherwise
the run closes as its session did, and the verdict starts the next round in Qory Apiary. If
qory cannot post the verdict, it closes the run `failed` and exits 1, so a verdict of `passed`
that the agent posted does not stand over a suite that did not pass. A call to the run API in
this step that fails, such as the post or the read of the agent's verdict, closes the run with
the end code `run_api_failed`. A post that a stop or a time limit cuts closes the run with no
end code. A stop of `qory run` that cuts the step posts the finding `suite` of the run's findings
with one request that has 5 seconds, which cover its GET of the findings and its POST
together, then the red verdict with the point `The full suite did not finish: the run was
stopped.` with a second request that has 5 seconds. A run with findings sends the
verdict from the findings instead, see [The findings of a run](run-reviews.md#the-findings-of-a-run). qory closes the run
`cancelled` with the reason `interrupted` and exit status 1, whether or not either post
worked. qory checks each verdict against the verdict format before it posts it.

The point has a text and, for a red suite, sometimes a fix, each on one line. The text is, in this
order of preference:

- For a session whose after step did not run, `The full suite did not run.`; the line before it
  has the cause.
- For a suite that did not start, `The full suite did not start: <cause>.` The causes at the launch
  are `the session's folder has no .git folder` and
  `qory could not read the commit the session started at`. For a script that ended before the
  command, the cause is `the script could not make a folder it needs` (70),
  `git could not clone HEAD of the workspace` (71), `git could not read HEAD of the workspace`
  (72) or `the image may lack sh or git` (127).
- For an after step whose container did not start or exited before the script (-1, 125 or another
  status, including a status file that is missing or garbled), the text is the cause alone. On a
  machine that runs macOS it is `The full suite needs a Linux machine, and this run's machine runs
  Docker on macOS.` Elsewhere it is `The full suite did not start, because its container exited
  with status <n>.`, or `... because its container did not start.` for -1. The line at the end
  of the run has the same cause in fewer words, so that it fits 100 characters with the prefix
  `qory run: `: on macOS `The full suite needs a Linux machine; this machine runs Docker on
  macOS.`
- With a host that the proxy refused while the after step ran, `Allow <host> in the run's policy,
  or change the suite: it failed after the refusal.` With more hosts, `Allow <host> and N more in
  the run's policy, or change the suite: it failed after the refusals.` The words take 77
  characters, so a host of up to 23 characters stays whole in line 1; qory cuts a longer host,
  which ends in `...`, only when the line would pass 100 characters. qory reads the hosts from
  `events.jsonl` in the run's folder: events `dev.qory.run.egress` with the decision `denied`
  and no channel, between the after step's `dev.qory.run.step_started` and
  `dev.qory.run.step_exited`. A host that is no name or address, or an address with a zone, is left
  out.
- `The full suite did not start: the after step used its <n> minutes before the command.` for a
  step cut at the limit before the command started.
- `The full suite did not finish: the after step reached its limit of <n> minutes.` for `timeout`
  after the command started.
- `The full suite failed: its command exited with status <n>.`

The fix is `Refused connections: the run's Connections tab, Denied.` for a red suite whose after
step had a refused connection in `events.jsonl` of the run's folder. A run from Qory Apiary has
none there, since its gateway keeps the refusals, so its point has no fix.

**Suite result file.** For each session whose after step ran, apart from a `skipped` one,
qory writes a suite result file in the run's folder, in
`review/suite-<n>.json`, where `<n>` is the session's number. Each session has a new file:
qory does not write over an existing one. The folder has mode 0700 and lies in the run's
folder, where Forager shows an agent's container only `sessions/<n>`, read-only, and qory
adds no mount of it, so no session can write or replace the file. The file has the members
`exit`, the exit status of the suite's command, or of the after step when the command did not
end, and `output_tail`, the last 200 lines of the after step's output, with each hidden
character written as `<U+XXXX>`. qory reads the output from the `dev.qory.run.log` events
of the after step in `events.jsonl` in the run's folder, and only the last 256 KiB of it.
When that cut falls inside a line, `output_tail` starts after the line break. When no line
with text starts in those 256 KiB, since they are part of one long line, line breaks, or
both, `output_tail`, and the proof of the finding `suite`, is `No line with text starts in
the last 256 KiB of the suite's output, so qory shows none of those bytes.` A run whose
events are not in the run's folder, as with a separate gateway, has an empty
`output_tail`. A suite that did not start has a file too: its `exit` is the script's, and
`output_tail` has what the script printed. A cause qory finds before the after step, such
as a session folder with no `.git` folder, has no file, since no after step ran.

`qory run` keeps in memory, for each session that wrote a file, the path of the file, the
commit of the marker line (empty for a suite that did not start or that left no marker),
the commit of the status file and how the suite ended, and replaces it with the record of
the next suite. A session that has no suite, or that is `skipped`, leaves the record of the
suite before, which still describes HEAD of a `skipped` session. The next session's after
step has the commit of that record's marker as its tested commit; a record with no suite
result file or no marker is no suite result, so the next session runs the suite. A session
with no suite because of a cause that qory finds before the after step, such as a plan
with no full command, also leaves the record before when HEAD is still the commit of that
record's marker; with another HEAD it replaces the record with a suite that did not start.

## Hooks between sessions

A repository adds a check after a session of a workflow with a workflow hook: an entry of
`harness.hooks` in its `qory.yaml`, at a hook point of the stack's workflow (see
`contracts/harness/v1/README.md`, §Workflow hooks). The compose writes the hooks to `hooks.json`
in the home. A run from a run code reads that file before each session's join and runs the hooks
of the session's workflow:

- a hook at a point with `at: end` runs after the agent exited and the suite's verdict is posted,
  on the commit that is pushed, before the push, so its result counts before the session's
  verdict does;
- a hook at a point with `at: start`, such as `before-matrix`, runs in session 1, the first
  session of the run: the start hooks of session 1's workflow, and those of every workflow of
  the run's stage, a loop's body included. qory finds the stage by the id in the documents'
  `process.stage`, among the stages of the composed `process.yaml`, `qory.process/v1` or
  `qory.process/v2`. So when record-demos opens Verify's run, the `before-matrix` hooks of
  verify-implementation run at session 1. They run after the fetch of the run's image and
  before the setup commands start the setup container, so no process of the setup runs beside
  them. The hooks at session 1's start count in the setup's
  limit of 30 minutes (see [Time limits](run-settings.md#time-limits)): a hook that runs at that limit is
  stopped and red, `it ran past the setup's limit`, and the run ends. Such a hook and a
  setup command in the setup container store nothing in Qory Apiary: no session runs yet, and Forager answers
  each request to the run API that no running session sent with 403
  `run_api_no_session`. The pushes from the session are checked as before.
- the records of the start hooks that ran at session 1 for a later workflow are not session 1's:
  they change no verdict of session 1. A later session whose answer names that workflow takes
  them as its own, so a red required one changes its verdict, and its `inputs.json` lists them
  in `qory.start_hooks` (see [What the run takes from the
  response](run-code.md#what-the-run-takes-from-the-response)).
- qory runs start hooks once, before session 1. A hook at the start of a later session of a
  shared run whose workflow's start hooks did not run at session 1 is red, never skipped, and
  its program does not run: `The start hooks of verify-implementation do not run: it is not in
  this stage.`, and the cause `its workflow is not in the run's stage`. That holds for a run
  with no `process`, a stage id that the composed
  `process.yaml` does not have, such as a stage added in Qory Apiary after the template was
  taken, and a workflow that is not in the stage. qory reads the stage's sequence from the
  composed file, so a sequence changed in Qory Apiary after the template was taken is not seen.

A run with no run code runs no hook, also one whose `inputs.json` has `qory.workflow`. When qory
cannot read `hooks.json`, or the file is not valid, the session does not join and the run closes
`failed` with the reason
`harness_invalid` and the line `qory could not read the run's hooks.`, with the cause on the next
line. The hooks at a session's end run after a
session that succeeded, in a run with or without a work branch, and after a failed session whose
work branch the push step pushes. A failed session in a run with no work branch runs no hooks at
its end, also when it wrote outputs: it stores no version of them. The hooks at the end also run
after an error of the suite when the push step pushes the work branch. When an end hook fails or
stops, qory pushes the branch with the failed end line and stores no output version. Here an end
hook fails when qory cannot post its verdict. After a session that left a fault file in the
outbox, no hook at the end runs and qory posts nothing for them (see [A fault file of the
harness](run-push.md#a-fault-file-of-the-harness)). A red hook, such as a program that exits 1, changes
neither the push nor the store. A restore that fails after a hook stops the push instead, see
**After each hook**. After a stop of qory run the hooks at the end do not run: each is red,
stopped, and qory posts no verdict for them. The hooks of a point run one after another, in the
order of `harness.hooks`. A stop of qory run while a hook at the start runs ends the run before
the join. A stop while a hook at the end runs, or while qory removes the setup container, reads
the programs or takes the snapshot before the hooks, closes the run cancelled, and qory posts no
verdict.

**The program.** In every session, qory reads each hook's program from git at `target_version`,
the commit that the run's fetch checks out and that the harness comes from, into a file in the
run's folder, `hooks/<session>/<index>`, which no agent writes. A run whose fetch takes no
`target_version` reads the programs from the commit that the fetch checked out. qory reads
that commit's id from the checkout once, before session 1's compose and before the switch to
the work branch; when it cannot read it, every program hook of the run is red and does not
run. So no commit of the work branch runs as a hook's program: not one that an agent of the
run wrote, and not one that an earlier stage of the work item pushed.

A work item that changes a check program runs the old program until the change merges: the
hook takes the program from `target_version`, not from the work item's branch. Only the named
program file comes from that commit. The files it calls, such as a package script or a lint
configuration, are the work tree's, and the reviewers see those in the change.

In session 1, qory reads the programs before the setup commands. In a later session of a shared run, it reads
the programs of the hooks at the end after the session, once it has removed the setup container,
which could write `.git` until then. qory checks the bytes of the commit, of each folder on the
path and of the file against their ids, so a change that an agent makes to the program during the
session, committed or not, does not run. A program whose path on that commit is a link, passes
through a link, or is a folder, a submodule or no file does not run, and the hook is red:
`Hook <name> is red: its program is not a file in the commit.`, with the cause on the next line.
A program, or a folder on its path, of more than 64 MiB does not run either:
`Hook <name> is red: its program is over 64 MiB.`, with the cause on the next line. When the check
of `.git` fails, git fails, or an object does not match its id, the hook is red with `Hook <name>
did not run, so it is red.` and the cause on the next line.

**git on this machine.** The agent and the run's setup write `.git` before the hooks run. So each
git that the hooks need runs with a private git directory
in the run's folder: qory checks `.git` as the push step does, copies its configuration there,
checks the copies, and points git at them, with `.git/objects` for the objects and no attributes
of `.git/info`. For the snapshot and the restore, qory writes attributes there that turn off each
conversion, such as `eol=crlf`, so git adds and writes the bytes of each file as they are. git
reads its configuration from the copies alone, with no ignore file of the user, and reaches no
remote. qory reads HEAD from the files of `.git`, with no git. The check and the copy run again
before each restore.
That git runs with `core.filemode` and `core.symlinks` on and `core.ignorecase` and
`core.precomposeunicode` off, whatever `.git/config` sets, so the restore puts back a link that a
hook replaced and removes a file whose name differs from a tracked one in case alone. qory fills
the snapshot's index from HEAD's files, not from the trees of its folders, so a tree object that a
process wrote over gives the snapshot another tree id, and the check after a restore returns a
difference when a hook changed files there.

**Where it runs.** Each program hook runs only behind a wall, in a container of the run's image
that qory starts with no network (`--network none`), no capability, the wall's user and limits,
no run variable and no route to qory or the run API. The checkout is mounted for writing at its
path, with its `.git` and `.qory` read-only over it, and the program read-only. The run's read
targets are read-only repositories in `.qory/repositories`, so a hook writes none of them, and the
snapshot and the restore cover the target alone. qory makes `.qory` before each hook when the
checkout has none, so a hook writes nothing to the outbox, `.qory/outbox`; with `.qory` a link or
a file, the hooks do not run and are red.
The program runs in the checkout's root with the hook's arguments and `HOME=/tmp`. Its output
goes into the run's log as a step of kind `host`, `hook <name> at <point>`, and to stderr, but
never to the status descriptor, so a line of the hook that starts with `qory run: ` stays in the
log. The log keeps the first 64 KiB of a line of the hook's output, masked, and ends a longer
line with `[qory cut the rest of this line]`. qory masks the line with the 24 KiB after the cut
before it cuts, and keeps the masked text of the bytes before the cut. A secret or a query value
that crosses the cut leaves none of its bytes in the log and shows as `***`, unless qory removes
the `***` as part of an escape sequence that starts before the secret. A secret whose text has a
run of `*` can show its first bytes before the cut, when the `***` of other secrets after the cut
match that run. An escape sequence that crosses the cut leaves none of its bytes. When the line
goes on past those 24 KiB and escape sequences take up bytes in them, qory moves the cut back
until 24 KiB of text without escape sequences follow it, in the line masked once. No byte counts
from the start of a sequence that has not ended at the end of the kept bytes, or 24 KiB before
that end, or that starts in those 24 KiB and stops at a byte that fits no sequence. When the
masks make the kept part longer than 64 KiB, qory cuts it at 64 KiB, also in a line of at most
64 KiB. Before the hooks at a session's end, qory removes the setup container.

**Limit.** A hook may take the `timeout_seconds` of `hooks.json`: the hook's `timeout`, else the
stack's `extending.hooks.timeout`, else 10 minutes. A hook past its limit is stopped and red, and
qory removes its container. When that removal fails, the container may still write the checkout:
no hook runs after it, no push follows, and the run closes `failed` with no reason and the line
`Hook <name>'s container was not removed, so no push follows.`, then `docker rm --force
qory-hook-<run id> failed: <docker's output>`. After a hook at the start, that line ends the run
before the join.

**After each hook.** Before the first hook, qory takes a snapshot of the checkout: every path that
git does not ignore, from HEAD and the working folder. After each hook it writes back each file
that differs. It removes each file and folder that git does not ignore and the snapshot does not
have, with `git clean -fd`. It repeats both until the checkout's tree is the snapshot's. qory
compares the bytes of each file, not its size and times, and puts back its mode and the modes of
the folders above it. A file under an ignored path, such as `node_modules`, stays as the hook left
it. The ignored paths are the ones of the snapshot's rules. The restore first writes back each
`.gitignore` and `.gitattributes` of the snapshot. It then removes each one that the hook added,
also one that a rule of its folder matches. A hook therefore changes no product code, test or lock
file that the push step commits, and it cannot write a verdict. The restore runs also after a stop
of qory run, for at most 10 minutes, the default limit of a hook. A second stop ends it. A restore
that ends before it is done fails, and the run ends failed, not cancelled. When the restore fails,
no hook runs after it and the run closes `failed` with no reason. After a hook at the end, no push
follows. The line is `qory could not undo what hook <name> changed; no push follows.`, with the
restore's error on the next line. After a hook at the start, the session does not join.

A restore fails when a hook leaves a repository, since `git clean -fd` keeps it: `the checkout has
a repository in <folder>`. Any entry `.git` in a folder below the top counts. When the checkout has
such a folder before the hooks, each hook is red with that cause and does not run. The folder of a
submodule entry does not count, nor does a folder that git ignores, such as `.qory/repositories`
with the read targets. A folder that qory cannot read, and that git does not ignore, makes each
hook red. The cause is the error of the read, with the path from the checkout, such as `open
<folder>: permission denied`. When a hook leaves such a folder and the snapshot does not have it,
the restore fails. The restore puts back the mode of a folder below the top and above a snapshot
file, also when a hook set it to 0. A pipe, a socket or a device that a hook leaves in a folder
that counts fails the restore. The error is `a hook made the pipe, socket or device <path>`. When
a hook leaves a pipe at a `.gitignore` or a `.gitattributes` that git reads, git's open of it does
not return. The restore then fails at its limit, with
`the restore ran past its limit of 10 minutes`.

A hook can add, change or remove a `.gitattributes` in an ignored folder. Such a change fails the
restore when git tracks a file in that folder or below it. The error is `a hook changed <path> in
an ignored folder with tracked files`.

qory leaves the folder of each submodule entry out of its git add. It compares the folder with its
state in the snapshot: each entry's path and mode, a file's bytes and a link's target. A hook that
adds, changes or removes anything there fails the restore with `a hook changed the folder <folder>
of a submodule entry`. A folder that the setup filled passes when the hook leaves it as it was. A
file there that the submodule's ignore rules match, such as a file in `__pycache__`, fails the
restore too. qory reads no ignore rules of a nested repository. A file that changes during the read
there fails with `<path> changed while qory read it`.

After 4 rounds, a restore fails with `the checkout still differs from the snapshot <id> after 4
restores`. So does a restore after more than 16 new `.gitignore` files in nested folders that each
match every file. The restore runs as qory's user; with a wall user that differs, a folder that the
hook made can stay, and the restore fails.

**Red hooks.** A program hook is green when its program exits 0. It is red when the program exits
with another status, runs past its limit, or its container does not start. An agent hook is green
or red by its report, see [Agent hooks](#agent-hooks). Also:

- a container that did not start has the line `the hook <name> is red.`, with the cause on the
  next line: `its container did not start, or its program exited with status 125`. docker run exits
  125 for both, so no line of the output goes into the cause;
- in a run with no wall every hook is red, with `Hook <name> is red: this stage runs with no
  wall.`; no hook runs on this machine.

In a run with findings, a red required hook raises its finding, and qory sends the verdict
from the findings, as for the suite. In a run with no findings: when a required hook is red,
qory posts `changes-requested` with one `run_again` point per red
hook, such as `The hook check-licences.sh failed: it exited with status 1.`, by the rules of the
full suite for a cause that the agent can fix: over no verdict or `passed`, the hooks' points; over
the agent's `changes-requested`, the agent's points and the hooks'; over the agent's
`escalate`, nothing. A verdict has at most 20 points: past 20 red hooks the
first 20 count. When the agent's points and the hooks' pass 20, qory posts nothing: `qory posted no
verdict for the red hooks: with the agent's points, it would pass 20 points`. A hook with
`required: false` changes no verdict. When the post of the hooks' verdict fails, the run closes
`failed` with the reason `run_api_failed`, as for the suite's verdict; a post that a second stop
or the time limit cuts closes it `failed` with no reason.

**Records.** qory writes `hooks/session-<n>.json` in the run's folder with each hook's name,
place, kind, verdict (`green` or `red`), the cause of a red verdict, and its findings. A red hook
has one finding in the form of the review report (`review-report.schema.json`), with the
reviewer name `hook-<index>` and the proof `failing check: hook <name> exited <n>`, -1 for a hook
with no exit status, followed by the cause, or `failing check: hook <name> ran past its limit of
<n> seconds`. The records of the hooks at a session's start are in the same file, which is
written also when the session does not join. The record of an agent hook that ran a session also
has `session`, the number of that session, and `report`, the path of its report file. Its findings
are those of its report. With no report that qory can use, it has one finding that qory writes:
with the fix `Run the hook <name> again in a run where it can start.` when the hook did not run,
and `Run another round.` when its session ran.

### Agent hooks

An agent hook (`agent` in place of `run`) runs as a session of the run. Every `review` hook is an
agent hook. The compose refuses an agent hook at a start point.

At a point with `at: end`, the hook runs after the session's agent exited and the suite's verdict
is posted. It runs in the order of the session's end hooks, before the hooks' verdict and the
push step. Its session:

- takes the next session number, see [A run of several sessions](run-code.md#a-run-of-several-sessions);
- gets the session's model key, and the hook's limit as its time limit (see **Limit**);
- gets none of the run's session secrets;
- reads the checkout read-only, with the session's home where the only agent is the hook's
  agent and the only skills are those that agent reaches;
- writes its report in the review form (`review-report.schema.json`) to the file at
  `qory.hook_session.report` of its `inputs.json`, outside the checkout, with the hook's agent
  as the reviewer;
- stores nothing in Qory Apiary: the run API refuses every POST of the session.

Before the hook's session joins, qory puts back `.git/hooks` as it was before session 1's setup,
so git runs no program that the session's agent left there.

The hook does not run, and is red, with `Hook <name> did not run, so it is red.` and a cause on
the next line, such as:

- `<runtime> runs no agent hook`, on a runtime other than Claude Code and Codex;
- the error of the restore of `.git/hooks`, when it fails;
- `qory could not read the stage's findings`.

The hook's `inputs.json` is the session's, with `qory.hook_session`:

- `report`, the path of the file that the hook writes its report to;
- `notes`, for an enrich hook alone, the path of the file that it writes its notes to, see
  [The notes of enrich hooks](#the-notes-of-enrich-hooks);
- `previous_findings`, the path of `previous-findings.json`: the hook's findings of the stage, in
  the form of `qory.review_session.previous_findings`. A hook with no findings yet, and a run with
  no findings, has no such member.

After its session, the hook is red in these cases, each with one line in the run's output. A
report of another reviewer is not in the review form.

- `the hook <name> is red: its report has a blocking finding`
- `the hook <name> is red: it wrote no report`
- `the hook <name> is red: its report is not in the review form`, and on the next line the cause
- `the hook <name> is red: its session failed`

After a session that failed, the later hooks still run. Two cases end the hooks:

- qory cannot join the hook's session at all, and has no result of it. The hook is red, and no
  hook runs after it. qory posts the hooks' verdict, and the run closes `failed` with no
  next-session request.
- the run ends during the hook's session: `the hook <name> is red: the run ended during its
  session`. No hook runs after it, and qory posts nothing. No push and no next-session request
  follow, and the run ends as that session ended.

In a run with findings, a required agent hook's report raises, repeats and closes the hook's
findings by `hook-<index>`, as a reviewer's report does (see [The findings of a
run](run-reviews.md#the-findings-of-a-run)). When qory has no report of the hook to use, such as when the hook
did not run or wrote none, it raises a blocking finding by `hook-<index>-run`, or repeats the open
one. That finding is not in the agent's `previous_findings`, and the hook's next valid report
closes it.

### The notes of enrich hooks

An enrich hook writes notes in Markdown for the agents that start after it. A program hook
writes them to the path in `QORY_HOOK_NOTES`, in a folder outside the checkout. An agent hook
writes them to the path in `qory.hook_session.notes`. qory copies a notes file that is not empty
beside every `inputs.json` that it writes later in the run, as `hook-notes/<session>-<index>.md`,
where `<session>` is the number of the session the hook ran at. It lists the copies in
`qory.hook_notes`, `[{point, hook, file}]`, with `file` relative to the folder of that
`inputs.json`. A later agent hook at the same session's end gets the notes too. qory copies no
link and no file over 1 MiB; `notes_skipped` in the hook's record gives the reason, such as `The
notes file is larger than 1 MiB, so no agent gets it.`

## The steps before the session

A workflow whose entry declares `before_session` (contracts/harness/v1/README.md) runs the
steps of a step manifest before its session, each in a step container, and the session reads
their results, read-only. Only a run from a run code has a workflow, and the steps run before
session 1 alone, see [A later session](#a-later-session-of-a-workflow-with-steps) for a
workflow that starts later. A [work item that needs no locked
check](#a-work-item-that-needs-no-locked-check) has no steps. qory needs the
docker wall with the setup outside: a run with no wall, or with `wall.setup: inside`, stops
before the setup and closes `failed` with `machine_setup_invalid`.

**Which manifest runs.** qory reads the work item's artifacts through the run API. The
version of `pinned_by.artifact` is the approved version in the session's launch snapshot.
Of the artifacts of type `artifact`, qory reads the one named `main`, or the only one, and
runs the manifest of its newest version, by number, that:

- is neither withdrawn nor a version of a cancelled run;
- a run of the workflow `pushed_by` wrote: its `writer.workflow` is that name. A version of a
  person, of a run with no workflow, or of another workflow never counts;
- has the member `pinned_by.member`, a whole number, equal to the number of that approved
  version.

A lock made again for the same approved version replaces the earlier one, so the newest
runs. Only a session of `pushed_by` may push the type. A version of that workflow whose
file qory cannot read stops the run, so an earlier version never runs in its place. The
version has one file, `<type>.json`, a JSON object of at most 16 MiB, whose member `member`
is the step manifest ([step-manifest.schema.json](../contracts/harness/v1/step-manifest.schema.json)).

**The order in the run's setup.**

1. Right after the fetch and the switch to the work item's branch, qory reads the manifest
   and copies the commits that the steps run on into a private git folder for each
   repository of the run, and for each change request folder: the commit under work, the
   branch's base commit (`branch_base` in `inputs.json`), each `put_back.base` commit, and
   the base commit that the branch had when the checks were locked, which differs from
   `branch_base` after a merge of the base. A commit that the checkout lacks is fetched by its id through the run's host proxy.
   Nothing that runs later can write these folders.

   Each step's clone has the branch's base commit and the base commit of the lock's time with
   their files, in the first run and in the second, without the history between them and the
   commit under work. So a locked check may name the base commit of its time: `git archive
   <commit>` works, and `git merge-base <commit> HEAD` finds no commit.

   When the manifest has a `put_back.base`, as in Verify's second run, qory first fetches
   history into each checkout that has a `put_back.base` commit, and into the run's
   repository for the lock's commit, through the run's host proxy. It fetches the history below the checkout's
   head, 100 generations on each shallow line at a time, until git finds each of that
   checkout's `put_back.base` commits as an ancestor of the head. In the run's repository,
   it fetches until git also finds the top-level `commit` of the lock version's document,
   when the document has one, also when every `put_back.base` is of a further repository.
   The checks of the session can then run `git merge-base --is-ancestor <commit> HEAD` in
   the checkout. qory fetches history at most 2000 commits deep below a head, and no tag;
   it writes no ref. Each fetch asks the forge for the checkout's head by its id. The
   checkout stays shallow: it has at most 100 generations below the deepest commit that
   git needed, on each shallow line. A further repository's checkout is the head of its
   default branch. A run with no `put_back.base` fetches no history here, and its clones have
   no base commit of the lock's time: the run's
   repository has its work branch's history back to its base, and each other checkout has
   its head commit alone.

   A commit that is not among the 2000 commits below the head stops the run before the
   setup. For the run's repository, line 1 is `The commit of a version of an artifact is
   not in the history that qory fetched.`, and line 2 is `Version <n> of <artifact>, which
   the workflow <pushed_by> pushed, was written at commit <id> of <path>. That commit is
   not among the 2000 commits below commit <head>, which this run checks out`. For a
   further repository, the text has `the head of the default branch of <path>` in place of
   `which this run checks out`. The base commit of the lock's time is the merge base of
   the branch's base commit and each of these commits; qory fetches more history when the
   checkout does not reach it. A fetch that fails stops the run with `The fetch of the
   history of repository <path> failed.` and git's line. A forge that speaks only git
   protocol version 0, and serves a commit by its id only at a branch tip, refuses the
   fetch of a head that is no longer a tip: when a further repository's default branch
   moved after the run fetched it, the run stops with that line, and git's line is `Server
   does not allow request for unadvertised object`.
2. The setup container starts with no credential and no run API, and runs the setup
   commands.
3. The steps run beside the setup container, or after its removal when the manifest has
   `start` (see item 4), each in a fresh clone outside the checkout and every folder of
   the session. No step reaches the checkout, `inputs.json` or the session's artifact
   folder. Only the image resolver of `start.resolve` and the command of a step with
   `harness: true` read the harness home, read-only, at `/opt/qory/harness`; the installs
   never do. When the harness is hidden, its text is masked in their output as in a
   session's (see [A hidden harness](run-code.md#a-hidden-harness)). A clone has only
   files of the commits that qory copied. A file that the setup writes in the checkout
   never reaches a step, even in a folder that git ignores. The setup commands do not run
   in a clone, so a submodule there is an empty folder until an install or the step's
   command fills it. The clones are in `step-clones/`, beside the inputs folder in qory's
   temporary folder (see [qory's temporary folder](#qorys-temporary-folder)). On a Mac whose disk ignores letter
   case, the clones are on a case-sensitive disk image, so the steps run there too (see [Step
   copies on a Mac](#step-copies-on-a-mac)). With installs, each step starts from what
   they left (see **Installs** in this section).
4. qory removes the setup container, once, also in a read run, and empties
   `.qory/artifacts` of the session's checkout, so nothing that the setup wrote there
   reaches the session. With the manifest's `start`, the setup container goes before the
   first step instead, since the app's start pulls images with the run's credentials (see
   **The app start** in this section).
5. `inputs.json` gets `qory.step_results`, the absolute path of the results, and the session
   gets that folder mounted read-only. Its folders have mode 0555 and its files 0444.

The steps and the session share the run's time limit, counted from the first step: the
session gets what the steps left. Steps that use the whole limit end at it, and the run
ends as a session at its time limit does: `cancelled` with `timeout`, exit 124, with
`Give the run a longer time limit: its checks before the agent used all of <limit>.`
The steps' time does not count in the 30 minutes of the setup's limit, which moves on by
the time they took. The results and the clones go when the run ends.

**Installs.** The manifest's `install` lists the commands that install what the steps
need, such as a project's dependencies from its lockfile, at most one for each repository
(see [The install commands of the step
manifest](../contracts/harness/v1/README.md#the-install-commands-of-the-step-manifest)).
In each pass, qory runs each install once, in the order of the list, in the folder of its
repository in a new clone. Each step then starts from a fresh copy of that clone and its
home folder, so no step sees what another step wrote. Each install runs in a separate step
container, with the read-only places of every step of the pass, the run's allow list and the
install's `minutes`. It gets no credential, except a package source marked `steps: read`
(see [A package source for checks](run.md#a-package-source-for-checks)). The installs run
again for the put-back copy. What an install writes to its home folder, such as a tool or a
download, reaches the step's command (see **The home folder of a step** in this section).
What it writes to a system path, or anywhere else outside the clone and the home folder, is
gone when the step's command starts: put such tools in the run's image. The installs' time
counts in the run's time limit, and an install's `minutes` do not shorten the step's.

When an install exits with a status other than 0, is stopped by a signal, or runs past its
`minutes`, the later installs and the step's command do not run, and the next step installs
again. The step's `result.json` then has `exit`, `signal`, `timed_out`, `limit` and `ms` set
to `null`, `oom_killed` set to `false`, and no `result_file`, and its folder has no `log`
and no `result`. `install` in `result.json` lists each install that ran, the failed one
last. In [the review after Verify](run-reviews.md#a-review-after-verify), a locked check of
the first pass whose install failed gets the finding
`An install before a check of <ID> failed, so the check did not run.`

**The app start.** The manifest's optional `start` gives the app that the steps reach: its
command, its port, its `minutes` and an optional image resolver (see [The app start of the
step manifest](../contracts/harness/v1/README.md#the-app-start-of-the-step-manifest)). qory
checks `start` with the rest of the manifest, before any step: a `minutes` over the run's
time limit stops the run as a step's does. `start.resolve` is the image resolver; the files
it writes, the caps on them and the lines of its failures are in [The image
resolver](../contracts/harness/v1/README.md#the-image-resolver).

Before the steps of each pass, qory starts the app:

1. It makes a copy for the app beside the step clones: the commits that the first pass runs
   on, or the put-back copy for the second pass.
2. It runs the image resolver on the copy, when the manifest has `start.resolve`.
3. It starts the app container from the copy, a container of the run's image with a Docker
   daemon, which pulls the images of `images.json` first, then runs `start.command` with
   `sh -c` in `/workspace`. The app container gets the variables and secrets that the setup
   container gets, the run's session secrets included, masked in its output. qory waits
   until a connection to `start.port` opens, within what the resolver left of
   `start.minutes`, and removes the copy.
4. When the app started, each step's command of the pass gets `QORY_APP_ADDRESS`,
   `http://localhost:<port>/`: a relay of qory in the step's container forwards that port to
   the app container. When the relay does not start, the command does not run, and the step
   has exit status 1 and the relay's error in its log. The app container goes after the
   pass's last step.

The app's port on localhost is taken in the check's container. A check that starts a server
on that port fails, because the port is in use. With Playwright's `webServer` on that port,
`reuseExistingServer: true` uses the running app, and `false` fails with `is already used`
(see [The app's port in a
step](../contracts/harness/v1/README.md#the-apps-port-in-a-step)).

When the app does not start, no step of the pass runs: each step gets the start's stop line,
which starts with its fix, as a step that stops does (see **A step that stops** in this
section). A failed pull, a start command that exits before its port opens, or a start past
`start.minutes` gives Forager's line, such as `Fix the app's start command: app step 4 exited
with 1 before port 8080 opened.` When the app's Docker refused a request, which happens
under `runc` (see [Nested Docker](run.md#nested-docker)), the line also says what the app asked
for, such as `The app asked for --privileged, and apps can't have that on this machine.`
When Forager could not remove the app container that did not start, the run stops with
Forager's line, as the container may still run. The run's image must allow Docker: on an
image without Docker, the run stops at the app's start with Forager's line.

When the app started and ends during the pass, no step left of the pass runs. After each run
of a step, qory reads whether the app has ended. Each step left gets the cause as its stop
line, and so does the step that ran, unless it succeeded or an install failed before it:

- `Make the app use less memory, or give the run more: it ran out during the checks.`
- `Check how much memory the app uses, or give the run more: signal KILL stopped it during the
  checks.` Docker does not report each time an app runs out of memory.
- `Fix the app: signal SEGV stopped it during the checks.`
- `Fix the app: it exited with 3 during the checks.`

`start.json` then has `ended`, with the cause. The second pass starts an app again. When qory
cannot read whether the app runs, the step keeps its result, the steps go on, and qory prints
`qory could not read whether the app still runs, so the checks go on:`, then the step and the
error.

**A second run of a locked check.** In a pass whose app started, a locked check whose
command exits with a status other than 0 runs once more, on the same app: the first request
to an app that just started can take longer than the check allows. A locked check is a step
whose id names a criterion, such as `ac-3-1`. The second run gets a new clone, home folder
and output folder, copies of the installs' folders when the manifest has installs, and has
the step's `minutes` again. Its result is the step's result, green or red. The step's folder
in the results has only the second run, only its output counts in the 256 MiB of the run,
and the run's log has both runs. A check that ran past its `minutes`, ran out of memory,
ended on a signal or had a failed install runs once, and so does one after which the app has
ended.

**The home folder of a step.** `HOME` is `/home/qory-step` in the container of each install
and each step. The folder is empty before the installs. Each step gets a copy with what they
wrote to it, such as a tool or a download, and qory removes the copy after the step. It is
not root's home: every step container runs as the wall user. System paths are not covered:
what an install writes to a system path, such as `/usr/local`, does not reach the step's
command. `HOME` is `/home/qory-step` in every step, also in a step with no install, so a
check does not find what the run's image has in the image's home folder, such as a tool's
settings file. Put such settings in the clone or under a system path of the image.

**The output and inputs of a step.** The command of each step gets an empty, writable
folder at `/run/qory/output`, which `QORY_STEP_OUTPUT` has. After the command, qory copies
it to `<pass>/<id>/output/` in the results: folders and regular files alone, at most 64 MiB
for a step and 256 MiB for all the steps of the run. A link, a pipe, a file that cannot be
read, or an output folder over a bound leaves no `output/`, and `output_refused` in the
step's `result.json` has the line, which starts with its fix. With the manifest's
`inputs`, the command also gets the files of each type from session 1's launch snapshot,
read-only at `/run/qory/inputs/<type>/`, which `QORY_STEP_INPUTS` has: the versions that
the session reads. When the snapshot has no version of a type, no step runs, and each step
gets `Have an earlier stage push <type>: the steps read it.` The session still starts.
Every step, install and image resolver container gets 1 GiB of `/dev/shm`, unless
`wall.shm_size` or `--shm-size` sets its size. See [The folders of a step's
command](../contracts/harness/v1/README.md#the-folders-of-a-steps-command).

**The variables of a step.** The command of a step with `variables: true` also gets each
variable of the setup container whose name a JSON file of its inputs lists, in a top-level
`variables` array: a file directly in `/run/qory/inputs/<type>/<name>/v<n>/`, at most 32
names in all. A name that the setup container lacks is left out, and each value is masked
in the step's log; a session secret is one of those variables. The step's installs, and a
step without `variables`, get none. When a `variables` member is not an array of variable
names, or the names are more than 32, the step does not run and gets ``Fix `variables` in
<type>/<name>/v<n>/<file>: list at most 32 variable names.`` A value with a line break
reaches the agent, the setup and the app, but not a step: in a step's variables, it ends
the run, as a value of more than 16384 bytes does, with Forager's line, such as ``Leave
<name> out of the step's variables: its value has a line break.``

**The results.** `step-results-1/source.json` names the version that the manifest came
from, with the SHA-256 of its file. `first/<id>/` has each step's `result.json`, `log`,
`install.log`, the output of the installs that it starts from, `result`, a copy of its
`result_file`, and `output/`, a copy of its output folder; `second/<id>/` has each step
of `put_back.steps`, run again on its put-back copy. When the installs wrote more than
1 MiB, `install.log` has the first 1 MiB, then the
line `[qory] The installs wrote more than 1 MiB of output: the run's log has all of it.`
With the manifest's `start`, each pass's folder has `start.json`, how the app's start ended,
and how the app ended when it did so before the pass; `start.log`, the app's output until
its port opened, when the app container ran; and `resolve.log`, when the image resolver ran
(see [The app start of the step
manifest](../contracts/harness/v1/README.md#the-app-start-of-the-step-manifest)). Each log
has at most 1 MiB, with the run's secret values masked. The app's variables are in no file
of the results. Before a review after Verify, and before it returns the work item for a
failed check, qory adds `second/put-back.json`, see [The list of changed check
files](run-reviews.md#the-list-of-changed-check-files).

**The judgement of the criteria.** Once the steps end, qory judges each acceptance
criterion from their results, outside every session, and keeps the judgement in the
process of `qory run`, which no session can write. A step counts for the criterion that
its id names: the criterion's id, a hyphen and a number, such as `ac-3-1` for a check of
`ac-3`. A step with another id counts for none. A criterion is not met when one of its
steps did not succeed on the commit, or in the put-back copy when `put_back.steps` lists
it, for a cause in the list of [A review after Verify](run-reviews.md#a-review-after-verify): no
result, stopped, a failed install, the time limit, out of memory, a signal, or an exit
status other than 0. A criterion with no step, such as one that a demo checks, is not
judged.

qory then refuses each push of a `verification` in the run, from a session or from the
push step, whose `matrix` has as `met` a criterion that is not met:

```
Change the state of ac-2 in the verification from met to not_met, and push again.
  Locked check ac-2-1 failed with exit status 1 in the put-back copy.
```

A `verification` that has the criterion as `not_met` is stored. The review after Verify
also reads the judgement, see [A review after Verify](run-reviews.md#a-review-after-verify). A file, or
a row of `matrix`, that has a member twice or a member name in another case is refused as
a push that cannot be read: `Send each member of the push once, in lower case`.

**A failed check or scenario.** In a run whose documents set `shared_run`, and whose
workflow's entry in the process has a `return`, qory returns the work item right after the
steps, and no session starts, when one of these holds:

- A check of a criterion, such as `ac-3-1`, exited with a status other than 0, ended on a
  signal, or was stopped at its time limit or because it used too much memory, in either
  pass.
- The app did not start, or it ended and so stopped a step. A step that names no criterion,
  such as one that films the demos, counts as stopped by an app that ended, also when it
  exited with 0.
- The result file of a step with `harness: true` has an entry in `failed_scenarios`.

qory prints `qory run: A check or a demo failed before session 1, so no session starts.` It
raises the findings that [A review after Verify](run-reviews.md#a-review-after-verify) raises for the same
failures, one for each criterion, scenario and locked check, and closes the findings of the
locked checks that passed. The problem of a criterion's finding is the line of its first
failed check, such as `A check of AC-2 failed with exit status 1.` When the app ended in the
first pass, the finding of a scenario also has the app's stop line. The findings of criteria
and scenarios close only in the review after Verify. qory then sends the verdict
`changes-requested` and the next-session request for session 1, `succeeded`, and the run
closes `succeeded`.

With no `return` in the entry, or with the entry in a loop, the sessions start, and the
review after them returns the work item. qory reads which holds from `run.can_return` of the
work item, after a failure alone and before it posts anything; a missing `can_return` counts
as false. When Qory Apiary answers the request with a session all the same, the run closes
`failed` with `Qory Apiary started a session after the failed check, although the work item
can return`.

The sessions start all the same when a step has no result that qory can read, had a failed
install, or was stopped for another cause than the app, also beside a failed check. They
start too when only a step that names no criterion failed, and in a run that continues at a
review.

**A step that stops.** A step that qory did not run, or stopped, or that failed when the
app of its pass had ended, gets its stop line in its `result.json`; the run goes on, and
qory prints:

```
qory run: <the stop line>
  Step <pass>/<id> stopped, and its result has this line. The session starts with the results of every step.
```

The line of a step that the app stopped leaves out the last sentence, and so does the line
of a step that the run's time limit stopped, which ends the run (see the shared time limit
above).

**What stops the run.** Each stop comes before the session joins and closes the run
`failed`. A stop marked `harness_invalid` closes with that end code, since the harness can
fix it; a failed read through the run API closes with `run_api_failed`, a failed read of
the launch snapshot with `machine_setup_invalid`, a step, an install or an image resolver
stopped for disk space with `step_out_of_disk`, and the others with `no_session`.

- No version qualifies, `harness_invalid`:
  `The work item has no <artifact> for version <n> of <pinned_by.artifact>, which the workflow <name> needs before its session`.
- Several artifacts of the type and none named main:
  `The work item has <n> artifacts of <artifact> and none is named main, so qory cannot tell which one has the steps of <name>`.
- A version of the workflow whose file qory cannot read, `harness_invalid`:
  `Version <n> of <artifact> <what is wrong>, so the steps of <name> did not run`.
- A manifest that breaks a rule of the schema, `harness_invalid`: the rule's cause, such as
  `minutes of step build is 45, and the run's time limit is 30.`, with `The steps are in
  version <n> of <artifact>, which the workflow <pushed_by> pushed, so none of them ran` on
  the last line.
- A run that cannot read the work item's artifacts:
  `The workflow <name> runs the steps of a version of <artifact> before its session, and this run cannot read the work item's artifacts`.
- A read of the versions through the run API that fails, `run_api_failed`:
  `Reading the versions of <artifact> failed, so the steps of <name> did not run.`
  with `Cause: ` and the cause on line 2.
- A run with no repository:
  `The steps before the session need a repository, and this run fetches no repository.`
  with `The workflow <name> runs steps before its session in copies of the run's
  repositories` on line 2.
- A host proxy that does not open:
  `The run's host proxy, through which qory fetches the run's repositories, did not open: <error>`.
- A private git source that qory cannot make: `Fetch the repository again: the private
  git source of its steps failed.`, with the repository and the failed git step on line 2,
  or a line about the repository's `.git` folder.
- A `repository` of the manifest that the run does not have, such as a step's:
  `Use a repository of the run for step <id>.` with `The run has no repository <value>.`
  on line 2. A value that is both a change request folder's `name` and the path of a
  repository of the run, in any case of letters, stops with the same line 1 and `<value> is
  the name of a change request folder and the path of a repository of the run.` on line 2.
- A folder of the steps that a mount of the run holds:
  `A folder that the run binds overlaps the folder of the steps before the session.` with
  `The steps before the session run in <folder>, outside every folder of the session, and
  the run binds <path>, which is, contains or lies inside that folder` on line 2.

### A work item that needs no locked check

A run has no steps and no `qory.step_results` when one of these holds:

- The work item has no version of `pinned_by.artifact`, approved or not, withdrawn or
  not. A version of a cancelled run counts only when a gate approved it. A work item on
  the fast track has none, and so may one that came from a person's change request.
- The approved version of `pinned_by.artifact` in the launch snapshot of session 1 has
  one file, `<type>.json`, a document of acceptance criteria, and no test checks a
  criterion that is not removed: its `check` is `Person` or `Demo: <title>`.
  A criterion whose `check` is `Tests` needs the locked checks, and so does a file that
  qory cannot read: the steps then run.

qory reads both once, before session 1. It still needs the docker wall, removes the setup
container and empties `.qory/artifacts` before the session.

### A later session of a workflow with steps

The steps never run before session 2 or a later session. A later session whose workflow
declares `before_session` reads the results of the steps before session 1: it gets the same
`qory.step_results`, the same folder mounted read-only, as session 1. So a stage whose
process starts another workflow first, such as one that runs only for some work items,
declares the same `before_session` on that workflow too. The later session starts only
when all of this holds, and the run stops before the session otherwise:

- Steps ran before session 1, or the run is of a [work item that needs no locked
  check](#a-work-item-that-needs-no-locked-check). Otherwise the run closes
  `failed` with `harness_invalid`: `Declare this workflow's before_session on the workflow
  of session 1 too.` on line 1, and line 2 names the workflow and the session.
- The workflow's `before_session` has the same `artifact`, `member`, `pinned_by` and
  `pushed_by` as that of session 1's workflow, so the results are those of the manifest
  version that the workflow would run. Otherwise the run closes `failed` with
  `harness_invalid`: `Declare the same before_session on this workflow as on the workflow
  of session 1.` on line 1.
- Each repository of the run's branch is at the commit that the steps ran on. A session
  that pushed since moved it, and the results are of another commit. The run then closes
  `failed`: `Start the stage again from the work item in Qory Apiary.` on line 1, and
  line 2 has both commits.

qory compares the commit that the last push moved the branch to, which is
`qory.start_commits` of the session. A session of a `write-no-push` run pushes nothing, so
that commit does not move there; a commit that such a session makes in its checkout is
not read here. The review after Verify stops when the checkout's `HEAD` is another commit,
see [A review after Verify](run-reviews.md#a-review-after-verify).

## The session that writes the locked checks

A workflow writes locked checks when the `before_session.pushed_by` of another workflow in
the composed stack names it. For example, with this stack, a session of `write-checks`
writes the checks that `check-lock` locks:

```yaml
workflows:
  write-checks:
    name: Write the checks
    access: write
  verify:
    name: Verify the change
    access: write-no-push
    before_session: {artifact: check-lock, member: step_manifest, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks}
```

qory limits such a session, so that the lock is pushed only after the checks script has
checked it, and the tests run only through the checks script. This applies to a run from
a run code. A review session keeps the limits that qory sets for a review. A stack with no
`before_session` gets neither these limits nor the push rule below.

**Use Claude Code or Codex for this workflow.** On any other runtime the run stops before
the session starts, with this line:

```
qory run: Use Claude Code or Codex for this workflow. Only on Claude Code or Codex can qory limit the commands of the session that writes the locked checks; <runtime> has no such limit.
```

On Codex, the session may run the same commands, with the skills folder of the Codex home in
the place of `<home>/claude/plugin/skills`, see [A limited session on
Codex](run-runtimes.md#a-limited-session-on-codex).

On Claude Code, qory changes the session's composed settings:

- `defaultMode` is `dontAsk`, so a command with no allow rule is refused, not asked
  about. Bypass mode, auto mode, the shell lines of skills and the bundled skills are off.
  The settings bind every agent of the session.
- The composed `Bash` allow rules are removed. The session may run only these commands,
  each in this one form. `<checks>` is the checks script of the harness home at
  `<home>/claude/plugin/skills/running-a-workflow/checks.cjs`, `<versions>` the
  `versions.cjs` in the same folder, `<in>` the run's inputs folder, `<inputs>` its
  `inputs.json`, `<workflow>` the session's workflow and `<lock>` each locked type. `…` is
  any text. `<folder>` is each artifact folder, where `qory artifact pull` may keep the
  session's files: the checkout's `.qory/artifacts`, at its path and in `/workspace`, and
  `/tmp/qory-artifacts`. When the session cannot write the checkout, it is
  `/tmp/qory-artifacts` alone. A checkout whose path has a `*` gets no rules for its
  `.qory/artifacts`; move it to a path without one:
  - `<checks> resume`, `<checks> changes`, `<checks> begin`, `<checks> fixes`;
  - `<checks> step begin checks <workflow> --inputs <inputs> …`;
  - `<checks> step end checks done`, `<checks> step end checks done --report …
    --attempt … --pushed <lock>/main/…`, `<checks> step end checks failed`, and
    `<checks> step end checks failed --report …`;
  - for each change request folder other than `.`, by its `name`: `<checks> step end
    checks done --folder <name>`, `<checks> step end checks failed --folder <name>`,
    `<checks> scope checks --inputs <inputs> --folder <name>`, `<checks> freeze checks
    --inputs <inputs> --folder <name>`, and `<checks> run targeted … --inputs <inputs>
    --folder <name>`;
  - `<checks> scope checks --inputs <inputs>`, `<checks> freeze checks --inputs <inputs>`,
    and `<checks> lock <folder>/<lock>.json --inputs <inputs>`;
  - `<checks> run locked --inputs <inputs>`, `<checks> run locked … --inputs <inputs>`, and
    `<checks> run targeted … --inputs <inputs>`, each `run targeted` without `--commands`
    or `--artifacts`;
  - `<checks> check points <folder>/points.json`, and
    `<checks> check questions --inputs <inputs> <folder>/questions.json`;
  - `<checks> notes …`, `<checks> starts … … …`, `<checks> report … <folder>/.reports/…`,
    and `<checks> findings open <in>/open-findings.json`;
  - `<checks> end <folder>/ --inputs <inputs>`, with the folder as `qory artifact pull`
    prints it, which ends in `/`;
  - `<checks> diff --from … --uncommitted`, the diff that the session passes to the check
    reviewer;
  - no other form of the checks script, so `probe`, `run lint`, `run types`, `run build`,
    `lock --verify`, `check <lock>`, `notes --tree`, and `run targeted` with `--commands`
    or `--artifacts` are refused;
  - `find … -maxdepth 1 -name .git -prune -o -type l -print`, and
    `find … -name .git -prune -o -type l -print`. A `find` that runs, deletes or writes,
    such as one with `-exec` or `-delete`, is refused;
  - `ls -a …`, `find … -name …`, and `grep -r -n -I
    --exclude-from=<home>/modules/core/skills/run-artifacts/secret-files.txt -- …`, with
    which the agent that writes the checks lists and searches files. The rule contains the
    home's path typed out, so the agent types the path, not `$QORY_HARNESS_HOME`: in
    don't-ask mode, Claude Code 2.1.346 denies a command with `$QORY_HARNESS_HOME`. The
    grep leaves out only the files that `secret-files.txt` lists, by name, and a `find …
    -name …` that runs, deletes or writes, such as one with `-exec` or `-delete`, is
    refused. qory adds `<home>/modules/core/skills/run-artifacts` to
    `permissions.additionalDirectories`;
  - `/qory/qory work-item show`, `/qory/qory artifact pull`, `/qory/qory artifact pull
    <type>`, and `/qory/qory artifact pull <type> --version <N>`;
  - `/qory/qory run verdict passed`,
    `/qory/qory run verdict escalate --points <folder>/points.json`, and
    `/qory/qory run verdict changes-requested --points <folder>/points.json`;
  - `/qory/qory artifact push questions <folder>/questions.json`. No other type is pushed
    from the session: the checks script pushes the lock;
  - `<versions> copy questions <N>`, which is refused with a `>` after it, `<versions> compare
    questions <N> <folder>/questions.json`, `<versions> time <type> <N>` for each locked
    type, and `<versions> time`;
  - git in four commands: `git status --porcelain --untracked-files=all`, `git diff
    --name-only --no-renames <commit>`, `git stash push --include-untracked -- ':/'
    ':!/[.]qory/*'`, and `git reset --keep <commit>`. Only `':!/[.]qory/*'` keeps every
    file of `.qory` out of the stash, tracked or not, whether git ignores `/.qory` or not.
    The `*` of the stash rule matches any text, so the stash also runs with other text
    there, such as `':!/[.]qory/x'`, which leaves only `.qory/x` out of the stash. Deny
    rules refuse the stash with a space after `[.]qory/`, such as a further pathspec, and
    with nothing after `[.]qory/`. They also refuse it with `$`, a backtick, `&`, `;`, `|`,
    `<`, `>` or `(` after `[.]qory/`, which can start a second command or a redirect. Deny
    rules refuse the diff and the reset with a word that starts with `-` or with a second
    word after the form, and the reset with a word that has a character no commit id has,
    such as the `~` of `HEAD~1` or the `m` of `main`. The rules match the command as it is
    typed: a word in quotes, or one that the shell builds, can pass them, and so can a short
    id or a name of hex digits and `-`;
  - for each change request folder other than `.`, the same git commands in the folder:
    `git -C .qory/change-requests/<name> status --porcelain --untracked-files=all`, `git -C
    .qory/change-requests/<name> diff --name-only --no-renames <commit>`, `git -C
    .qory/change-requests/<name> stash push --include-untracked -- ':/' ':!/[.]qory/*'`,
    and `git -C .qory/change-requests/<name> reset --keep <commit>`, with the deny rules of
    the diff, the stash and the reset above. No rule allows any other `git stash` or `git
    reset`, so the session cannot run one.
- A command that sets a variable first, such as `QORY_HARNESS_HOME=/tmp/x <checks> …`,
  matches no rule, so the session cannot run the checks script of another home. Claude
  Code splits a command at `&&`, `;`, `|` and the like, and each part must match a rule.
- The file tools may write the checkout, `/workspace` and the artifact folders, but no
  `.git` folder or `.git` file at any depth, those of the repositories under
  `.qory/repositories` included.

Claude Code still runs its read-only commands, such as `ls`, `cat`, `grep` and `find`,
with no rule. A subagent of the session, such as the agent that writes the checks, gets
the same rules.

Only a session of the workflow that `pushed_by` names may push or withdraw a version of
the entry's `artifact`. A session of any other workflow, a review session
included, and a run with no workflow, get a refusal, whether the agent pushes or the
push step stores an output:

```
Leave check-lock to a session of write-checks.
  This session runs implement, and no other workflow pushes check-lock.
```

In a run with no workflow, the second line is `This run has no workflow, and no other
workflow pushes check-lock.` When two entries name the same `artifact`, a session of
either `pushed_by` may push it, and the first line names both, joined with `or`.

When the session pushes a lock type, qory gives the push check a fresh clone of the
session's work, read-only at `/qory-push-check/clone`, and passes it with
`--clone /qory-push-check/clone`. The clone has the head of the checkout, each further
repository at its start commit under `.qory/repositories/<path>`, and the folder of each
change request other than `.` at its head under `.qory/change-requests/<name>`. A session
pushes only to the target and those folders, so a file that a lock lists in a read target
must be in its start commit. In the copy of the inputs that the
check reads, the entry of `qory.start_commits` for the checkout has the clone's path. The
check can then compare the lock with the files of the commits, which the session cannot
change. Before the clone, qory checks each folder as the push step does. When the folder
or the commits are not allowed, the push gets 422 `push_check_failed`, and `qory artifact
push` exits 4 with `Fix the cause below, and push again.` and then `The check of repository
<path> failed: <cause>.` Examples are a hard link under `.qory`, a head that does not descend
from the commit where the session started, and a commit that has `.qory`,
`.qory/repositories` or `.qory/change-requests` as a link or a file. When git or a read of
the folder fails, the push gets 503 `push_check_unavailable`.

## Step copies on a Mac

qory runs each step before a session (see [The steps before the
session](#the-steps-before-the-session)) in a copy of the change. The copy must be on a
disk that tells letter case apart: on a disk that ignores case, a step could write a file
that it may only read through the same name in another case. A Mac's disk ignores case
unless you formatted it otherwise.

On such a Mac, qory keeps the step copies on a case-sensitive disk image,
`~/Library/Caches/qory/step-volume.sparsebundle`. The first run creates the image and
mounts it under `/Volumes`, as `qory-steps-<your user id>`. The image stays mounted for the
next run, and macOS unmounts it at a restart. After each step, qory removes the step's copy
and home folder, and after each pass those of the installs. All are on the image, and the
image keeps the disk space that they used: it grows with each run, up to 64 GB. To get the
space back, delete the image while no run is going; the next run creates it again.

If qory cannot make the image, each step stops with `Run on Linux, or put the run folder on
a case-sensitive volume, then run again.` on line 1. The last line of the stop is `qory
could not make a case-sensitive disk image for the step copies: <cause>.`, where `<cause>`
is the error of `hdiutil`. If the image exists and only its mount fails, as after a run
that stopped while it created the image, delete the image while no run is going, then run
again.

The container engine must share `/Volumes` with its containers. This was checked with
OrbStack on macOS 26.7.1, which shares it with no setting. It was not checked with Docker
Desktop.

## qory's temporary folder

qory keeps the files of a run that grow with its repositories and installs in qory's
temporary folder, `<cache>/qory/tmp`: `~/Library/Caches/qory/tmp` on macOS, and
`$XDG_CACHE_HOME/qory/tmp` or `~/.cache/qory/tmp` on Linux. These are the inputs folder, the
step clones, the review copies, and the git folders that qory fetches commits into. Each run
makes new folders there and removes them when it ends. As it starts, a run removes the
folders that a killed run left there more than 24 hours ago. On a machine of a pool, the
cache folder is in `home-user/` of the run's folder, which the pool removes after the run.

qory does not use the system's temporary folder for these files: on some systems, such as
Ubuntu 26.04, `/tmp` is in memory and often holds only a few GiB, which an install in a step
can fill. Keep free space on the disk of your cache folder: a step stops when less than
1 GiB is left there.

If qory's temporary folder cannot be written, the run stops before the session with `check
the folder <folder>: qory run could not write the run's inputs there: <cause>`. If the cache
folder has no path, because `HOME` is not set, it stops with `set HOME: qory keeps the
temporary files of a run in the cache folder, and the lookup of that folder failed:
<cause>`.

## The route to qory

Each run has a route from its session to `qory run`. A program in the session sends a plain
HTTP request to the URL in `QORY_HOST_URL`, `http://host.qory.invalid`, through
`HTTP_PROXY`, with any method and path. The run's proxy hands the request to `qory run`,
walled or not, with the number of the session that sent it. The session's setup commands
with `wall.setup: inside` get `QORY_HOST_URL` too; the setup container of `wall.setup:
outside` gets neither the variable nor the route.

qory serves no path on the route. Each answer is JSON, `{"error": <code>, "message": <text>}`:

| Status | `error` | When |
|---|---|---|
| `404` | `not_found` | a request of the session that runs |
| `503` | `session_not_running` | a request of another session of the run, or one with no valid session number |

In a run of several sessions, the route serves each session while it joins, by the number
the gateway gives it: one more than the session before. A session that the gateway numbers
otherwise ends the run `failed`, with `qory run: Update qory or Forager.`, then `The gateway
numbered the session <n>, and qory served session <m> on its route`.

The run's proxy answers some requests itself, in the same form, such as `503` for a request
outside a session's launch, `413` for a body over 1 MiB, and `429` for more than 10 requests
of the run in a second. Each request of the route is a `dev.qory.run.egress` event with the
channel `qory_host`.
