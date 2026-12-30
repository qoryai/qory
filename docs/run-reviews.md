# Reading and review sessions

## Read workflows

Two values set what a run of a workflow from a run code may do on the checkout:

- The workflow's access in the stack, `workflows.<id>.access`: `read`,
  `write-no-push`, or `write`. A workflow that sets no access, and one the stack does
  not declare, is `read` (see `workflows` in `contracts/harness/v1/README.md`).
- `access` in the run's documents, from Qory Apiary: `read`, `write-no-push`, or `write`.
  Documents with no target have no `access`, and the workflow's access applies alone.

In a run whose documents set `shared_run`, a third value can lower one session:
`session_access`, `read` or `write-no-push`. The documents have it for the first session, and
each next-session answer for the session it starts. A session whose answer has none is not
lowered, whatever the session before had. A value above the session's level changes nothing.

A session takes the lowest of them, in the order `read`, `write-no-push`, `write`. A
workflow declared `write` with `access: write-no-push` in the documents gives a
`write-no-push` run, and so does a workflow declared `write-no-push` with `access: write`.
A workflow declared `write-no-push` with `access: read` gives a read run.

A `write-no-push` run has a writable checkout, no push step, no outbox, and stores no
output: qory pushes no commit of its sessions and creates no branch on the forge. This holds
also for a run whose documents have `access: write` and whose workflow is declared
`write-no-push`. When such a run sets `shared_run`, qory merges the base into the work branch,
tests the merge commit and pushes it before the first session (see [The merge of the
base](run-code.md#the-merge-of-the-base)). With no wall, such a run stops with `write_needs_wall`, as a write run does.

A session below `write` cannot push a type that `deliver` of the documents lists. `qory
artifact push` exits 4 with `Leave <type> to a session that may change the target.` and `This
session may not change the target, and the run delivers <type> to it.` It can push every other
type.

On Claude Code, every walled session that may write runs with `permissions.defaultMode` set
to `bypassPermissions`, over the mode of the composed settings, also when a person is at
its terminal: Claude Code asks no approval for an edit or a command. The wall, the deny
rules and the PreToolUse hooks of the composed settings are the limit. qory removes
`permissions.disableBypassPermissionsMode`, which would turn the mode off, from those
settings, sets `permissions.blockReadsOutsideWorkingDirectories` to `false`, so Claude Code
asks no approval for a read outside the working folders or a command it cannot parse, and
sets `disableAllHooks` to `false`, so the agent cannot turn the hooks off in
`/tmp/qory-agent-home/settings.json`, which it can write. A deny rule stops only the tool
call it names, not the same action through the shell: a deny of `Edit(//workspace/a/**)`
does not stop `echo x > /workspace/a/f` in `Bash`. The agent's container has the harness
home read-only, also in a session with a Docker daemon: see [Nested
Docker](run.md#nested-docker). An image that the run builds is used by its reference, and has
nested Docker only when its entry of `wall.images_allow` sets `docker: true`.

A read run is a run whose level is `read`: either value is `read`. A workflow declared
`write` with `access: read` in the documents gives a read run, and so does a workflow
declared `read` with `access: write`, unless the documents set `shared_run` (see [A reading
session in a run that writes](#a-reading-session-in-a-run-that-writes)). A read run sees the
checkout read-only:

- Forager binds the workspace read-only in the agent's container, and the checkout's
  mount is read-only. A write into the checkout inside fails with `Read-only file
  system`.
- `qory artifact pull` and `qory artifact push` keep their files in `/tmp/qory-artifacts`,
  the store of a run that cannot write its checkout. `qory artifact pull` prints that
  directory. See
  [Commands of a work item](run-work-item.md#commands-of-a-work-item).
- On Claude Code, the run's settings deny `NotebookEdit` and every edit under the
  checkout, with `Edit(//<checkout>/**)` and `Edit(//workspace/**)`, and each command
  of the modules' `read_denied_commands`, with `Bash(<words> *)` and `Bash(<words>)`.
  They allow `Bash(/qory/qory artifact *)`, `Bash(/qory/qory run verdict *)`,
  `Bash(/qory/qory work-item *)`, `Bash(/qory/qory destination *)`,
  `Read(//tmp/qory-artifacts/**)`, `Edit(//tmp/qory-artifacts/**)` and
  `Read(//tmp/qory-destinations/**)`, add `/tmp/qory-artifacts` and
  `/tmp/qory-destinations` to `permissions.additionalDirectories`, set
  `permissions.defaultMode` to `dontAsk`, and set `disableAutoMode` and
  `permissions.disableBypassPermissionsMode` to `disable`, so no mode of the session runs
  a tool that no rule allows, beside what the composed settings contain. Inside the wall,
  `qory` is at `/qory/qory` and not on `PATH`. On Codex, a walled run's
  `rules/read-access.rules` allows the same `qory` commands and forbids each command of
  `read_denied_commands`. On the other runtimes, the read-only mount is the only change.

  `permissions.additionalDirectories` keeps the store and the clones readable when the
  composed settings set `permissions.blockReadsOutsideWorkingDirectories`. A folder on that
  list must exist when Claude Code starts, so qory makes `/tmp/qory-artifacts` and
  `/tmp/qory-destinations` in the container before the agent starts, each empty with mode
  700. If the image has something at either path, the run stops before the agent starts,
  and the error line starts with the fix.

  So the agent reads what it pulled and makes what it pushes in `/tmp/qory-artifacts`, with
  Claude Code's `Read` and `Write` tools:

  ```
  /qory/qory artifact push review /tmp/qory-artifacts/review.md
  /qory/qory run verdict escalate --points /tmp/qory-artifacts/points.json
  ```

  Every other write stops at `dontAsk`, apart from Claude Code's memory folder,
  `/tmp/qory-agent-home/projects/<project>/memory/`, which Claude Code lets the agent write
  with no rule. That folder does not reach the checkout: it is in the run's transcript
  folder in the run directory when Forager binds one, and in the container otherwise. An
  `Edit` or `Write` allow in the composed settings opens the rest of the container, and the
  deny rules and the read-only mount still stop a write to the checkout.
- A run with no setup binds your checkout read-only. A run with a setup gets a copy, as in
  [A run that may write works in a copy](run-push.md#a-run-that-may-write-works-in-a-copy): the setup
  works in the copy, so it cannot write your `.git`, the agent has the copy read-only, and
  nothing comes back from it. The fetch of a run's repository still writes the working folder.
- qory removes the setup container after the setup and before the agent starts, in the
  wall step `remove the setup container`, so every process in that container has ended
  when the agent starts. A read run's agent cannot reach a service that the setup started:
  the name `qory-setup` does not resolve, so a connection to `qory-setup:5432` fails. A run
  that gets the push step keeps the setup container until its session ended, and qory
  removes it before the step. A walled write run of several sessions whose session keeps no
  work has it removed before the next-session request. Any other run keeps it until the run
  closes. A workflow with
  steps before its session is the exception, read or write: qory removes the setup container
  once, after the steps (see [The steps before the session](run-checks.md#the-steps-before-the-session)).
  If a workflow's
  agent needs such a service, declare the workflow `write`, and check that `access` in the
  run's documents is not `read`.

A read run gets no Docker daemon, also on an image with Docker. A read run with no wall
or with `wall.setup: inside` cannot see the checkout read-only. It stops after the compose, before the image's fetch,
the setup and the agent, exit 1. qory closes the run `failed` with the
reason of the stop, in place of `no_session`. Line 1 shows the cause, and the reason is
not in the text. When line 1 has more than 100 characters after `qory run: `, `so …`
moves to line 2 and the detail is line 3, as in both samples:

- With no wall, as a run with `--run-code-file` and `--gateway` and no `wall` section
  has, `read_needs_wall`:

  ```
  The workflow <workflow> only reads the checkout and the run has no wall,
    so the run did not start
    A run with no wall mounts nothing read-only; the code is used
  ```

- With `wall.setup: inside`, `read_needs_setup_outside`:

  ```
  The workflow <workflow> only reads the checkout and wall.setup is inside,
    so the run did not start
    A setup inside runs in the agent's container, which sees the checkout read-only; the code is used
  ```

A read run whose setup container was not removed stops before the agent starts, exit 1,
because a process in the container can still write the checkout. qory closes the run
`failed` with the reason `read_needs_setup_removed`:

```
The setup container of this run was not removed, so the session did not start
  A process in the container could write the checkout: <error>; the code is used
```

The limit of the steps before the agent's start, or a signal, that ends the removal closes
the run as it closes a setup that it cuts short: `cancelled` with `timeout`, exit 124, or `cancelled` with `interrupted`,
exit 1.

A read-write mount from `--mount` or `wall.mounts` stops a read run after the compose, exit 2,
with the line `The mount <folder> is writable, so the run did not start`. A mount at the
checkout's exact path stops nothing: qory makes it read-only.

A read run with no setup whose checkout or working folder is your home folder or qory's state
directory, or contains one, stops after the compose, exit 2, since the agent could read every
file there:

```text
The folder <folder> is your home folder, so the run did not start
  A read run binds the folder into the agent's container; the code is used
```

A run of a workflow from a run code where neither value is `read`, a run given a run key
with no run code, and a run you start yourself see the checkout writable.

If neither value is `read` for a run from a run code, qory needs a wall: without
one, the agent runs as this machine's user and can change every file that user can. Such
a run with no wall stops after the compose, before the image's fetch, the setup and the
agent, exit 1. qory closes the run `failed` with the reason `write_needs_wall`, in place
of `no_session`:

```
The workflow <workflow> writes to the checkout and the run has no wall,
  so the run did not start
  A run with no wall runs the agent as this machine's user; the code is used
```

A run given a run key with no run code, and a run you start yourself, have no run code
and so no access: neither stops when the machine has no wall.

A walled write run from a run code gets no copy and binds the checkout itself. It stops after
the compose, exit 2, when its checkout or working folder is your home folder or qory's state
directory, or contains one, since the agent could change every file there, and when it contains
the folder of the runs' copies, `qory/runs` in your cache folder, since the agent could change
the copies of other runs:

```text
The folder <folder> is your home folder, so the run did not start
  A write run from a run code binds the folder into the agent's container; the code is used
```

### A reading session in a run that writes

In a run whose documents set `shared_run` and have `access: write` or `write-no-push`, a
session is a reading session when its level is `read` and its workflow has no
`review_group`. Its workflow declares `read`, or its `session_access` is `read`. It can be
any session of the run, also the first:

- It sees the run's checkout as the session before left it, read-only, with the rules of a
  read run (see [Read workflows](#read-workflows)). It gets no Docker daemon and no outbox,
  and qory removes the setup container before it starts.
- qory commits, pushes and stores nothing for it, and runs no full suite after it. In a write
  run, qory merges the base after it (see [The merge of the base](run-code.md#the-merge-of-the-base)).
- With no wall, with `wall.setup: inside`, or when the setup container is not removed, it
  stops the run with the reason and the lines of a read run. Before a later session, the
  first line ends with `so the session did not start`.
- The session after it has the run's level and the writable checkout again.

The run's level is the level of its first session above `read`. When session 1 is a reading
session, the checkout, its branch and the setup are those of a run that writes.

### A review session in a run that writes

Every session of a run has the run's level, with two exceptions: a reading session (see [A
reading session in a run that writes](#a-reading-session-in-a-run-that-writes)) and a review
join. A review join is a later session whose level is `read` and whose workflow has a
`review_group`, after a session above `read`. A run at `write-no-push`
pushes no commit of its sessions, so its review join reads the commit that the checkout is
at and no suite, see [A review after Verify](#a-review-after-verify). The
workflow of any other later session must have the run's level, or the run stops before the
session as in [A run of several sessions](run-code.md#a-run-of-several-sessions). A review join never
raises the level, and the session after it is at the run's level again, so a session at
`write` can follow a review join and push.

A run of several sessions can also start at a review: Qory Apiary starts it to continue a
run that ended in that review, such as one whose model key reached its limit. Its session 1
is a review join too. It reads the commit that the work branch is at. The suite of that
commit ran in the earlier run, so `qory.review_session` has no `suite_result`. The first
session above `read` after it sets the run's level. Until then, the level is the access of
the run documents. For a review after Verify, it is the lower of that access and the access
of the workflow whose locked checks run again.

Before a review join, qory checks what needs no folder: a wall, a setup outside the agent's
container, a runtime that qory has a tool limit for (Claude Code), no copy of the checkout for the run, a branch with a pushed commit, a suite result
file of that commit when the working folder's `qory.yaml` sets `commands.test`, a run API,
a round, and a wall user whose uid is not qory's. A run that fails one of them stops
before qory makes any folder or runs the copy container, `failed`, with the cause on the
first line and `; the code is used` at the end. Then qory removes the setup container, if
the run still has one, as for a read run, so no service or process that the setup started
is there while the session reads. An error of the removal
stops the run before the join, with `read_needs_setup_removed` and the line `The setup
container of this run was not removed, so the session did not start`, and on the next
line `A process in the container could write the checkout: <error>`. The review session
reads a fresh copy of the commit that the run pushed, not the checkout:

- qory makes three folders for the join, beside the inputs folder in its folder
  `qory-inputs-<n>`, which no mount reaches, each named by the session's number: `review-copy-<n>`,
  `review-work-<n>` and `review-reports-<n>`. A repeated round, or a stage that starts
  again at round 1 in the same run, gets new folders. A step `copy the pushed commit for
  the reviewers` runs a session in a container of the run's image, with no network, that
  binds the checkout's `.git` read-only and the copy's folder writable. The session writes
  the files of the pushed head of the target repository, with no `.git`, to `commit/`, and
  the diff from the base commit of the review to that head to `commit.diff`, see [The
  findings of a run](#the-findings-of-a-run). It first copies the objects of the pushed
  head and the base commit, with their trees and blobs, into a new git
  folder with no alternates, through `git pack-objects` and `git index-pack`, which hashes
  each object, and reads only that folder after: an object of the checkout whose bytes do
  not have its id stops the copy. It checks every object against its id, and leaves a link
  or a submodule of the commit out of the copy. A check that fails stops the run before
  the join, with the cause on the first line. When the copy passes its limit, the limit
  line shows the step name. Before the next session qory removes the copy and the working
  folder; the reports folder stays until the run ends. qory reads the reports once, when
  the session has ended.
- The session's working folder is `review-work-<n>`: an empty folder that qory makes, bound
  read-only. The commit's files are not there, so the runtime finds no
  `.claude/agents`, `.claude/settings.json`, `CLAUDE.md` or `.mcp.json` of the commit as
  its configuration. The copy's `commit/` folder is a second read-only mount, at its path
  on the machine, which is the same path in the agent's container, as for the reports
  folder. `qory.review_session.commit_folder` is that path. The checkout is not bound, and
  a mount inside the checkout stops the run before the join. The join's spec is a copy, so
  the next session joins with the run's spec: the checkout, writable.
- The join gets one more mount, writable: the session's reports folder, which qory makes
  new and empty, mode 0700, owned by qory's user, whose uid is the wall user's (`user` of
  the wall in `forager.yaml`). A wall user with another uid than qory's stops the run
  before the join. Right before the join, qory checks that the folder lies outside the
  working folder, the artifact folder and the harness home, in no folder that the session
  can write, is empty, and has one mount, and that every other mount of the join is
  read-only. The settings of the session allow `Edit` of that folder, which covers the
  Write tool, since the folder lies outside the working folder and `dontAsk` denies a write
  that no rule allows; they still deny `Edit` of the copy.
- `qory.outbox` is not in the join's `inputs.json`, since the join binds no checkout that
  has an outbox.
- `qory.review_session` in the session's `inputs.json` has `commit`, the pushed head,
  `commit_folder`, `diff`, `reports`, `suite_result` and, when the stage has one,
  `build_report`: the newest version of the artifact type `build-report` that the stage
  wrote, one file. The files are read-only copies in `review-session/` of the inputs
  folder. `suite_result` is the suite result file of the commit, see [The full
  suite](run-checks.md#the-full-suite). When the run has no suite result for the pushed commit and that
  commit is the start commit of the last session with a suite, which made no commit and ran
  no suite, there is no `suite_result`. When the working folder's `qory.yaml` sets no
  `commands.test`, there is no `suite_result` either, and for a commit after the base qory
  prints `<name> has no test command in qory.yaml.`, with the name of the working folder's
  change request, or the path of its repository when it has none. qory takes the round
  from `stage.round` of the run API's work item, which it reads again before each review
  join, and checks the round against `stage.rounds` when that is set. `stage.rounds` is
  the round limit of the loop the work item is in, or of the stage's last loop after the
  work item passes it; otherwise it is null, as in a stage with no loop.
- `qory.review_session.outputs` has, keyed by type, each output that the stage declares
  whose type has a `json_schema`: the document of the newest version that the stage wrote
  for the run's target, neither cancelled nor withdrawn, inline. A type with no
  `json_schema`, such as `spec` or `screenshot`, is left out, and so is a type with no such
  version. With none left, the member is left out.
- A run whose documents list change requests in folders other than the working folder has
  `qory.review_session.repositories`, one entry per such folder: `name` and `folder` as
  `qory.change_requests` has them, `base`, the newer of the base that Qory Apiary stores for
  the folder's name and where the folder's branch meets its base, or its start when it has
  neither, `commit`, its pushed head, `commit_folder`, the read-only copy of that commit,
  and `diff`, from `base` to `commit`, in `review-session/commit-<name>.diff`. A finding in
  such a folder names its file `<name>: <path>`. An entry has `suite_result`, the folder's
  suite result file in `review-session/suite-result-<name>.json`, when the folder's
  `qory.yaml` sets `commands.test`. The review reads the folder's suite as it reads the
  working folder's, with the same stops and the same case with no `suite_result`, and line 2
  of a stop starts with `The folder is <name>.` When the folder's `qory.yaml` sets no
  `commands.test`, the entry has no `suite_result`, and for a folder with commits qory
  prints `<name> has no test command in qory.yaml.` The build report is of the working
  folder.
- The review reads the suite of the last session that ran one. The commit of that suite is
  the one in the marker line that the after step printed before the suite's command ran,
  see [The full suite](run-checks.md#the-full-suite), never the one in the status file, which the
  suite's code can write. A review session whose run has no suite result for the pushed
  commit when the working folder's `qory.yaml` sets `commands.test` and that commit is not
  the start commit of the last session with a suite, no marker for it, no run API, no
  round, or a pushed head that the last suite did not run on does not start: the run stops
  before the join, `failed`, and the first line of the error is the cause. A later session
  that starts reviewers and is no review join gets no `qory.review_session`. A review join
  in a run at `write-no-push` reads no suite, see [A review after Verify](#a-review-after-verify).
- The full suite runs after the session that wrote, on the commit that is pushed: with what
  the agent left uncommitted, committed as `Changes left by run <n>`, and the merge of the
  base. After a session that ran no suite, a pushed head with such a commit has none, and the
  review join stops with `The agent left changes uncommitted, so the suite did not run on the pushed commit
  and the review did not start`, with the pushed head and the suite's commit on line 2, or
  the session's start commit when the session made no commit and ran no suite.
- A write run has one repository that it pushes, the target in the working folder. The
  review reads that one.
- The diff starts at the base commit of the review, and `previous_findings` is the file of
  the findings of the earlier rounds, see [The findings of a run](#the-findings-of-a-run).
- Reviewers judge a change to the project's agent settings files against the work item.
- On Codex, the session keeps the limits of [A limited session on
  Codex](run-runtimes.md#a-limited-session-on-codex). On Claude Code, the agent's arguments end with
  `--tools Read,Grep,Glob,Skill,Write,Agent,Bash`, so the
  session has no edit tool, and the settings of the session deny `NotebookEdit`
  and every edit under the copy's `commit/` folder, `//workspace/**` and each other folder that
  the session only reads, set
  `permissions.defaultMode` to `dontAsk`, and allow these rules, each once, beside what the
  composed settings contain:
  - `Bash(<harness home>/claude/plugin/skills/running-a-workflow/checks.cjs *)`, the checks
    script of the skill running-a-workflow;
  - `Bash(<helper> run verdict *)`, `Bash(<helper> work-item show *)` and
    `Bash(<helper> artifact pull *)`, three commands of the qory in the wall;
  - `Read(//<folder>/**)` for `/tmp/qory-artifacts`, where `artifact pull` writes, the
    copy's `commit/` folder, the reports folder, and `review-session/`, `start-artifacts/`,
    `hook-notes/` and `start-hooks/` of the inputs folder;
  - `Read(//<inputs folder>/inputs.json)` and `Read(//<inputs folder>/outputs.json)`;
  - `Edit(//<reports folder>/**)`, which covers the Write tool.

  `permissions.additionalDirectories` lists the same folders, so that a `Read` of them
  works under `dontAsk`. The list has no rule for `destination`, for `artifact push`, for
  another command of `work-item`, or for an `Edit` outside the reports folder. A command
  that no rule allows is denied. The settings also set `disableSkillShellExecution` to
  `true`, over a `false` of the harness: Claude Code checks the `` !`command` `` lines of
  a skill against the Bash rules of the session, also for a reviewer with no Bash, so a
  reviewer that loads a skill could otherwise run them. They set `disableBundledSkills`
  to `true`, so the session has only the harness's skills, and `disableAutoMode` and
  `permissions.disableBypassPermissionsMode` to `disable`, so no mode of the session runs
  a tool that no rule allows; each over the value of the harness. A read run that is no
  review join keeps the rules of
  [Read workflows](#read-workflows).
- The session has no push step, stores no output and no version, and runs no full suite.
  The commits that the sessions before it pushed stay on the branch. A run that merges the
  base merges it after the session, see [The merge of the base](run-code.md#the-merge-of-the-base).
- A review session that records `changes-requested` or `escalate` keeps its verdict.
  `passed` is accepted only when the last verdict of the same workflow on the work item is
  `passed`, in the current stage, on the commit that the session reviews. A later verdict
  of another workflow does not change that. A verdict with a `stage` gets 422
  `push_check_failed`: line 1 is `Record the verdict with no stage: qory sends the verdict
  after the round.` and line 2 is `The session sent a stage.` After the session, qory
  reads the reports and sends the verdict of the round, see [The findings of a
  run](#the-findings-of-a-run).
- A read-write mount other than the checkout, a checkout that overlaps qory's cache folder
  or the harness report, a run with `wall.setup: inside` and a runtime other than Claude
  Code and Codex stop the run before the join. A review join gets no Docker daemon. A read-write mount and an
  overlap with the cache folder or the harness report show the lines of a read run, which
  show the cause and end with `so the run did not start` (`The mount <folder> is
  writable, so the run did not start`). These stops end with `so the review did not
  start`: `The workflow <workflow> only reads the checkout and the run has no wall, so the
  review did not start`, `The workflow <workflow> only reads the checkout and wall.setup
  is inside, so the review did not start`, `qory cannot limit
  the tools of a review session on <runtime>, so the review did not start`, with `Use Claude
  Code or Codex for this workflow` on line 2, and, for
  a mount that contains the checkout or lies inside it, `A mount contains the checkout or
  lies inside it, so the review did not start`.

### The findings of a run

A run whose work item has a stage with a `round`, and a target, reads and posts
the findings of the work item through the findings calls of the run. The posts of one run
go one at a time. A call that fails stops the run with the cause on the first line, and
qory sends no verdict after a post that failed. A read of the findings that gets no response,
429 or a status of 500 or above is sent again first, for up to 2 minutes, and `qory run`
prints the line `qory run: a download failed; trying again for up to 2 minutes`.

- A session that writes starts with `open-findings.json` in its inputs folder, read-only:
  each open finding of the work item and each finding that a person accepted, each with
  its replies. Each has the `state` `open` or `accepted`. On an open finding,
  `answered` is true when it has a reply after it was last raised, repeated or reopened:
  Build has done its part, and the next review closes or repeats it. `previous_findings`
  has `answered` too. The session gets no file when the work item has no such finding, and
  qory removes the file of the session before.
- When a session that writes starts, qory reads the highest pass of each `fix:f<n>` row in
  the newest `build-ledger` version of the stage, from any writer. The ledger is
  cumulative, so a row of a pass (1 for the first run of a step, one more for each later
  run) at or below that number ran in an earlier session. The harness writes a pass of 1
  to 100. When another run or a person wrote that ledger and qory cannot read it, the
  session starts and posts no reply. qory cannot read a ledger that is not the JSON of
  the ledger, that has not one file of at most 4 MiB under a plain file name, or that has
  a row with a pass below 0 or above 100. qory prints two lines: `qory run: this session
  posts no replies: build ledger version <n> fails qory's checks`, where `<n>` is the
  ledger's version number, and `qory run: ` with the first check that the ledger fails, in
  the words of that check's error, such as `qory run: Row 1 of the build ledger has the
  pass 101, and the harness writes 1 to 100`. Both lines also go to the status descriptor.
  A ledger that this run wrote and qory cannot read, and a ledger that cannot be fetched,
  stop the run before the session.
- After the push step of a session that writes, and before the next-session request, qory
  reads the newest `build-ledger` version of the stage that this run wrote, and posts a
  reply for each `fix:f<n>`, when `f<n>` is open and has no reply since it was raised or
  repeated. The reply is the `reply` (`fixed` or `disputed`, with a reason of 1 to 2,000
  characters) of the row of the highest pass above the one that session started with,
  among the rows that have a reply. A step with no such row posts nothing, so a repeated
  finding gets no reply of an earlier session. A stage with no build ledger posts no reply.
  When the highest pass that the session started with is above each pass of this run's
  ledger for an open finding that has a reply there, qory posts no reply for it and prints
  `qory run: <n> replies of the build ledger are not posted: an earlier ledger has a
  higher pass`, with the number of such findings, and `qory run: 1 reply of the build
  ledger is not posted: an earlier ledger has a higher pass` for one.
  A reply that a run stored in its ledger and did not post before it ended is not posted
  by a later run: the findings have no time that tells it from a reply that was posted.
- The diff of a review join starts at the base that Qory Apiary stores for the run's
  target, and at the commit that the run started at when it stores none. With a stored
  base, qory takes the newer of it and `qory.branch_base` of the run, by the rule of
  [A review after Verify](#a-review-after-verify): after a merge of the target into the
  branch, the diff leaves out the merged commits of the default branch. A stored base that
  the checkout lacks is fetched by its id, at depth 1, through the run's host proxy, before
  the copy step. `qory.review_session.previous_findings` is the file of the findings that
  the group's reviewers raised in the rounds before, with their replies; it is left out
  when there are none. The file has the open findings, the findings that a run closed and
  the findings that a person closed. A finding that a person closed has `"closed_by":
  "person"`, and its `state` is `accepted` or `dismissed`; any other finding has no
  `closed_by`. With the id in the file, a reviewer raises no new finding for a problem
  that a person closed. A report that repeats such a finding leaves it closed: a run
  cannot open it again.
- After a review session that succeeded, qory reads `<reports>/<role>.json` of each
  expected role: each member of the review group whose `paths` match a file of the change,
  and each member with an open finding of the stage. A finding with no `id` is raised, one
  with an `id` is repeated, and each `closes` entry closes its finding. A report is
  invalid when it has more than 100 findings or more than 100 closes, or an `id` twice in
  its findings or twice in its closes. A role with no valid report ends the run, see
  [A reviewer with no valid report](#a-reviewer-with-no-valid-report). An open check finding
  `report-<role>` is from a run of an earlier release: a valid report closes it. When the
  work item has a base for the target and qory read the list of changed files in full, the
  `report-<role>` finding of a role that is not expected is closed as fixed with the reason
  `No file of the change needs a report of <role>.`.
- qory masks the point, the problem, the fix, the proof, the reason and the place of each
  event before it posts, as it masks the text that it prints: the values of the run's
  secrets and the shapes of a key. The reports and the build ledger are files that the
  agent wrote, and the run's mask list has not seen them. A cause that quotes such a
  file, such as the name of a member that the report format does not have, is masked
  before it is cut, so a secret that the cut would split leaves no part of it. The
  cause shows `<value>` for the value that a pattern of the report format rejects.
- qory posts the events in batches of at most 100 events and 8 MiB. A Build run, a run
  that pushes its target, sends the base of the target with the first batch of its first
  post. So does a `write-no-push` run whose merge of the base qory pushed (see [The merge of
  the base](run-code.md#the-merge-of-the-base)). The base is `qory.branch_base`, the commit where the
  run's work branch was cut from the target's history, so the runs of one take in send the same base until a run
  cuts the branch again or merges the target into it. When a take in continues the branch
  of an earlier take in, the base is where that branch was cut, so the review after Verify
  shows the work of both take ins. When a step has no event, qory posts the base alone, with
  `"events": []`: after the full suite of a session, a skipped suite included, after
  a session and its push step when it has one, also with no suite and no review join, after the replies of the
  build ledger, and with the findings of a review join. The findings list
  the bases of the current take in, so the first run of a new take in sends its base
  again. qory sends no base when the findings list the same base for the target, and a
  run sends the base once. A run with no repository target, or with no
  `qory.branch_base`, sends no base. A base is for one target, compared by its collection
  and its address, so the base of one repository is not the base of another repository of
  the same collection. The folder of each change request other than the working folder has
  its own base, sent with the folder's `name` beside the target, and qory lists
  `/bases/<N>/name` in `must_understand`. A folder's merged base replaces only the base of
  its name, and the review's diff of the folder starts at that base.
- When the take in already has another base, Qory Apiary refuses the base with 409
  `base_changed` and keeps the base it has. The run goes on and prints `qory run: Qory
  Apiary did not store <short commit>, where this run's branch was cut, because this take
  in already has a different base commit. No action is needed.`, and qory sends the batch
  again without that base. The refusal does not have the base, so qory reads the stored
  bases: the refused base is the one whose target and name have another base stored. This
  happens when a run's branch was cut at a newer
  commit of the default branch: after a cancelled run, or a run that pushed nothing, and a
  move of the default branch, or after a merge of the target into the branch. A review join
  and the review after Verify then diff from the newer of the stored base and the cut of
  the branch, see [A review after Verify](#a-review-after-verify).
- qory then sends the verdict of the round: `passed` when the post lists no open blocking
  finding of the stage, `changes-requested` with no points otherwise. When the verdict
  `passed` gets 409 `open_blocking_findings`, qory sends `changes-requested`.
- When the session recorded `changes-requested` or `escalate`, qory posts the events and
  sends no verdict; after a `passed`, it sends the verdict of the round too. When the
  session recorded a verdict and left no report, the round has no event of a report, and
  the missing reports do not end the run. A `report-<role>` finding of a role that
  is no longer expected still closes, and so do the other findings of the round.
- The full suite of a session raises the check finding `suite` when it is red, did not
  start or was stopped, repeats it while it is open, and closes it as fixed when the suite
  is green. qory posts it where it posts the verdict of the suite, so a session that did
  not succeed posts none.
- Each red required program hook of a session raises the finding `hook-<index>`, source
  kind `hook`, by `hook-<index>`, or repeats it while it is open; the hook green closes it as
  fixed. A required agent hook's findings follow its report, see [Agent
  hooks](run-checks.md#agent-hooks).
- After qory posts the findings of the suite or the hooks, it sends the verdict from the
  stage's open blocking findings, by the verdict that the session recorded:
  `changes-requested` with no points over `passed` or none while one is open; `passed`
  when none is left, the session recorded none, and the post closed a blocking finding;
  nothing over `changes-requested` or `escalate`. Over a kind that only a later version of
  the verdict format has, qory posts the suite's or the hooks' verdict as in a run with no
  findings. A suite whose cause the agent cannot fix ends the run as in a run with no
  findings. qory sends each verdict once per session. For a session whose workflow has
  `judges: false`, qory posts the findings of the suite and the hooks and sends no verdict,
  except over such a kind. For the hooks of a review join, qory posts their findings, and the round
  sends the verdict; when an agent hook of the join could not join, qory sends it.
- `open-findings.json` and `previous_findings` are each at most 64 MiB. A larger file is
  not written, and the run stops before the session. For `open-findings.json`, line 1 is
  `Close findings of the work item in Qory Apiary, then start the stage again` and line 2
  is `open-findings.json would have <n> bytes, over the 64 MiB that a session reads, so
  the session did not start`. A finding that a person closed is not in that file. For
  `previous_findings`, which has the closed findings too, the line is `previous_findings
  would have <n> bytes, over the 64 MiB that a session reads, so the review did not
  start`. When the work item is taken in again, it starts with no finding.
- A GET lists at most 500 findings. When it lists 500, the work item may have more, so qory
  stops the run with `The GET of the findings lists 500, its limit, so <what qory did not
  do>` on line 1, before it writes `open-findings.json` or `previous_findings`, decides to
  repeat or close a finding, posts, or sends a verdict. When the GET that follows a post
  whose response was lost lists 500, the batch is stored: line 1 is `Findings batch <k> of
  <n> is stored, so <what qory did not do>`, and line 2 is `The GET of the findings lists
  500, its limit, and the work item may have more findings`.
- The round of the review after Verify also has the findings for Verify's result, see
  [A review after Verify](#a-review-after-verify).

## A review after Verify

Verify takes two sessions of one run at `write-no-push`. Before them, qory merges the base
into the work branch, tests the merge commit and pushes it (see [The merge of the
base](run-code.md#the-merge-of-the-base)), so the locked checks, the Verify session and the review have
that commit. A base that moves during the run is not merged. The Verify session writes its
checkout, pushes nothing, runs no full suite and starts no reviewer. Give Verify's
workflow `judges: false` in the harness, so that its session records `escalate` or no
verdict, see [The verdict of a session that does not
judge](run-code.md#the-verdict-of-a-session-that-does-not-judge). qory does not check this: a
workflow at `write-no-push` that judges and has no `review_group` records any verdict.
The review after Verify is a review join: a later
session whose level is `read` and whose workflow has a `review_group`, as the review of a
write run is, see [A review session in a run that
writes](#a-review-session-in-a-run-that-writes). Its reviewers write their
reports to a folder that the Verify session's agent cannot write, and qory sends the
verdict.

In a run at `write-no-push`, a session at `write-no-push` whose workflow declares
`access: write-no-push` and a `review_group` stops the run before it starts, `failed` with `harness_invalid`:
`Remove review_group from this workflow, and start its reviewers from a later workflow
at read.` on line 1 and `The workflow <name> starts reviewers in a write-no-push
session, so the session did not start` on line 2. Give Verify's workflow `judges: false`
and no `review_group`, and start the reviewers from a workflow with `access: read` and
the `review_group`.

A locked check is a step that qory runs before session 1 of the run, from the step
manifest of the approved lock, see [The steps before the
session](run-checks.md#the-steps-before-the-session). Each runs in the first pass, on the commit under
review; the steps that the manifest lists for the put-back copy run again in the second
pass. In either pass, a check that exits with a status other than 0 on the app that qory
started runs once more, and the second result counts (see **A second run of a locked
check** in that section).

The review after Verify differs from the review of a write run in what it reads:

- **The commit.** The sessions pushed nothing, so the review reads the commit that the branch
  of the work item is at, qory's merge of the base when there is one. The copy container compares it with the commit that it reads
  from the checkout's `HEAD` file, by the full id. The container reads the `HEAD` file and
  the file of the ref that it points to, and runs no git for it. When they differ, the
  run stops, `failed`, with `The checkout's HEAD is not the commit the review reads, so
  the review did not start` on line 1. The container also stops the run when the git
  folder keeps its refs outside the files that it reads: a `commondir` file, a `reftable`
  folder, or a `config` that sets `refStorage` or `worktreeConfig` as a key (a branch
  named `fix-worktreeConfig` does not stop it). It stops the run too when the git folder,
  or `refs`, `HEAD`, `packed-refs`, `config`, or a part of the path of the ref that `HEAD`
  points to, is a link, since git follows a link that the container may not have, and
  when `packed-refs` has a ref name twice, since git may take another line than the last.
  Before the copy, qory fetches the base of the diff when the checkout lacks it, and that
  step stops the run when the git folder's `config` has a key that neither `git init` nor
  the fetch writes, such as `core.fsmonitor`.
  The setup container is removed before the copy, so no process of the run writes the
  checkout while the copy is made, and the join does not mount the checkout. A file that
  the Verify session left uncommitted is in neither the copy nor the diff, and no hook or
  setting of the checkout's git folder runs for the reviewers.
- **No suite and no build report.** `qory.review_session` has `commit`, `commit_folder`,
  `diff`, `reports` and, when the stage has them, `previous_findings`, `verification` and
  `outputs`, and no `suite_result` or `build_report`. `verification` is the path of a read-only copy
  of the newest version of the artifact type `verification` that the stage wrote, one
  that is neither cancelled nor withdrawn. A version with another number of files than
  one, or with a file name that has a folder in it, stops the run: `Store the verification
  as one file with a plain name, then start the stage again` on line 1 and `The newest
  verification, the version <id>, has <n> files, so the review did not start` on line 2.
- **The step results.** `qory.step_results` is the folder of the results of the locked
  checks, at the path where the sessions before read it, bound read-only. A run that
  starts at this review, see [A review session in a run that
  writes](#a-review-session-in-a-run-that-writes), runs the locked checks again before it:
  the steps of the workflow that wrote the newest `verification` of the stage, or, when the
  stage has none, of the first workflow of the stage that has `before_session`. A run whose
  session 1 ran no steps stops before the review: `Declare before_session on the workflow
  of session 1 in the harness, then start the stage again.` on line 1 and `The review
  after Verify reads the results of the steps before session 1, and this run ran none, so
  the review did not start` on line 2. For a [work item that needs no locked
  check](run-checks.md#a-work-item-that-needs-no-locked-check), the review starts without step results.
- **The changed check files.** When the step manifest has a `put_back`, qory writes
  `second/put-back.json` into the step results before the review session starts, see
  [The list of changed check files](#the-list-of-changed-check-files). The review session
  cannot write it. For each further repository of `put_back.base`, the session also gets a
  read-only copy of the repository at the commit that the steps ran on, with no git
  folder, at the path `review_copy` of the file. qory makes the list and each such copy
  from the commits that it copied before the setup ran, and reads nothing of a checkout.
  On Claude Code, the settings of the review session allow it to read the step results
  and each such copy, and deny it an edit of both. For a change request folder of
  `put_back.base`, the entry has the folder's `name` as `repository` and no `review_copy`:
  the copy is the folder's `commit_folder` in `qory.review_session.repositories`, which
  must be of the commit that the steps ran on.
- **Findings are required.** A run that reads no findings of the work item stops before
  the review with `The run reads no findings of the work item, so the review did not
  start`.

The base of the diff is the base that Qory Apiary stores for the target, else
from the version of the stage's input that a run wrote, that is neither cancelled nor
withdrawn, and that has a `head` member that is that commit, where the type marks the
members `x-qory-fill: pushed-head` and `x-qory-fill: pushed-base` and the file
references the target's collection and repository. A version that a person wrote is
not read. The push check of a session's `qory artifact push` stops a version that sets
`pushed-base`, so the version of a run has the base that qory filled. A session of an
earlier run may still set `pushed-base` in a direct push, so qory accepts the base of a
version only when it is one of two commits, which it works out from the target version,
from `pushed_commits` and from the artifact versions of the work item, before the setup
and with no fetch and no git: the target version, or the start that a write run takes
from the versions before the run that wrote the version. That start is found as the
start of a run is: of the versions of the target's artifact that a run before the writer
wrote and a person did not cancel, the newest of the writer's stage, else the approved
one; and of the commits that the run of that version pushed to the branch of the working
folder, the newest that a version of that run references once. `pushed_commits` is ordered by
run number and then by push order, so the runs before the writer are the ones whose
entries come before the first entry of the run that wrote the version; an entry that a
person cancelled does not count. Only a version of a type that has a `deliver` entry in
`process.yaml` and a required member that qory fills with the pushed commits
(`x-qory-fill` set to `pushed-commits`, and listed in the root `required` of the
schema) confirms a commit: a session can store a version of another type under the
name of the delivered artifact with `--name`, write the file of a type that has no
such member, and leave out a member that is optional. A pushed commit that no such
version confirms is no start, so a base with it stops the run. With no such version, no
confirmed commit, or no entry of the writer, only the target version counts. A failed
read of the file of the change request version stops the run with
`Fetching the change request version failed, so the review did not start` on line 1, and
a failed read of the file of a version of an earlier run stops it with
`Reading a version of an earlier run failed, so the review did not start` on line 1.
Any other base stops the run, `failed`, with
`The base of the change request is not the start of its run, so the review did not start`
on line 1 and, on line 2, the version, its run, the base, and the commits that the run
could have started at. qory reads a cancel when it reads the work item, not when the
writer started. The target version is the one that the run which wrote the version had,
`writer.target_version` of the version in the run API. When Qory Apiary does not send
that member, the target version is this run's: if the target then moves between Build
and Verify, the review stops, because the first Build run's base is neither this run's
target version nor an earlier start. When neither has one
base, the run stops, `failed`,
with `The run has no base commit for the diff, so the review did not start` on line 1.
The start commit of the run is never the base, and nothing that the session writes is
read as a base.

For a work item that came from a change request and has no acceptance criteria, see [A
work item that needs no locked check](run-checks.md#a-work-item-that-needs-no-locked-check), the base
is the one that Qory Apiary stores, else `qory.branch_base`: where the change request's
branch meets its `base_ref`, or the target version with no `base_ref` or one that qory
could not read. With neither, the run stops with the same line 1. Any other work item with
no locked check gets the base of the pull-request version, as above.

When the base is the one that Qory Apiary stores, qory then takes the newer of that base
and `qory.branch_base` of the Verify run: the merge base of the reviewed commit and the
target version, which the run fetched at its start. A review join in a Build run takes the
newer of the two by the same rule, with `qory.branch_base` of the Build run. When the
stored base is not in the history of the reviewed commit, the diff starts at
`qory.branch_base`. When one commit is in the history of the other, the diff starts at
the later one. When neither is, the diff starts at `qory.branch_base`. With no
`qory.branch_base`, the base stays. So when the stored base is older than the commit
where the branch was cut, for example after a cancelled run and a move of the default
branch, the diff has no commits of the default branch. A merge of the target into the
branch moves `qory.branch_base` to the merged commit, so the merged commits are not in the
diff either. qory reads the history of the commits through the run's host proxy, into a
separate folder, before the copy step. A failed read stops the run with `qory could not
read the history between the two base commits, so the review did not start` on line 1. A
second run helps when the read failed for a passing reason, such as the network. When the
forge no longer has the stored base, taking the work item in again stores a new base.

When a check or a demo scenario fails before session 1 and the workflow's entry in the
process has a `return`, the work item returns with no session and no review, see **A failed
check or scenario** in [The steps before the session](run-checks.md#the-steps-before-the-session).

After the review session, qory posts the round as for a review join, with no base, and
adds findings for Verify's result. Each is blocking, so the verdict `passed` needs none of
them open:

| Cause | Source of the finding | `by` | Point |
|---|---|---|---|
| The stage stored no verification | check `verification` | `verification` | `Verify stored no verification for this commit.` |
| The newest verification of the stage is one that qory cannot read as a verification of the commit, see the list after this table | check `verification` | `verification` | `The stage has no verification of this commit that qory can read.` |
| The newest verification of the stage has a `criteria_version` other than the version of the acceptance criteria that the run reads, see the paragraph after the list | check `verification` | `verification` | `Verify stored no verification of the newest acceptance criteria.` |
| A row of `matrix` has the state `not_met` | criterion `<id>` | `locked-checks` | `<ID> is not met.` |
| qory cannot read the file of the acceptance criteria that the run reads, see the paragraph after the list | check `verification` | `verification` | `The acceptance criteria could not be read.` |
| A criterion of the acceptance criteria that the run reads, not removed, is not in `matrix` | criterion `<id>` | `locked-checks` | `<ID> was not verified.` |
| A scenario is in `failed_scenarios` | scenario `<id>` | `demo-evidence` | `Demo "<title>" failed.` |
| A locked check of the first pass did not succeed, see the second list | check `locked-check-<step id>` | `locked-checks` | see the list |

`<ID>` is the criterion's id in upper case, such as `AC-1`. `<title>` is the `title` in the
newest `demo-evidence` of the scenario that the stage stored. With no title that qory can
read, the point is `A demo failed.`

A row of `matrix` with the state `person` raises no finding, as a person judges it.

qory cannot read a verification, and the problem of the finding has the cause, when:

- qory could not fetch its file;
- it is no JSON object, or a member that qory reads has another JSON type;
- it has no `criteria_version`, `matrix` or `failed_scenarios`;
- its `target_version` is another commit than the one under review;
- `matrix` is empty, so no criterion was checked;
- an id or a state has a form that `verification.schema.json` does not have.

The version of the acceptance criteria that the run reads is the approved version of
`before_session.pinned_by.artifact` in the launch snapshot of Verify's session, the one
that the lock is pinned to, see [The steps before the session](run-checks.md#the-steps-before-the-session).
A run with no lock, as its criteria need no locked check, reads the same version.
A newer version that no gate approved does not count. A verification of another version,
such as one of an earlier round on the same commit, counts as none. qory reads the
version's one file, `<type>.json`, for the ids of the criteria that are not removed. A
version with another number of files, a file of more than 16 MiB, or a file that is no
document of acceptance criteria makes every verification count as none, and a failed
download stops the run with `Fetching the acceptance criteria failed, so the review did not start`
on line 1.

For a [work item with no acceptance
criteria](run-checks.md#a-work-item-that-needs-no-locked-check), `matrix` may be empty, and qory
ignores `criteria_version`. The open finding of a criterion closes unless the verification
lists the criterion as `not_met`.

A finding of the check `verification` closes as fixed when the stage has a verification of
the commit and of that version of the criteria. A finding of a criterion closes when
`matrix` has the criterion as `met` or `person`, or when that version no longer has the
criterion or has it removed. A criterion that this run's steps have as not met gets
`<ID> is not met.` whatever the verification records, also one of an earlier run
(see **The judgement of the criteria** in [The steps before the
session](run-checks.md#the-steps-before-the-session)). Its problem is the row's evidence when `matrix`
lists it as `not_met`, and the line of the first step that did not succeed, such as `Locked
check ac-2-1 failed with exit status 1.`, when `matrix` lists it otherwise. A
criterion that `matrix` leaves out gets `<ID> was not verified.` instead. Either finding's
proof has the step's cause, for Build, see
[The cause of a criterion that is not met](#the-cause-of-a-criterion-that-is-not-met). While a later verification leaves
another criterion out, qory repeats its finding. A finding of a scenario closes when
`failed_scenarios` no longer has the scenario. When the scenario fails again with another
cause, qory closes it as dismissed with `The cause changed.` and raises a new finding.

A locked check of the first pass gets one finding, for the first cause in this order:

1. `A check of <ID> has no result.`: qory found no `result.json` of the step, or could
   not read it.
2. `A check of <ID> did not run to its end.`: the step did not run, qory stopped it, or it
   failed and the app of its pass had ended. For a step that names no criterion, the end of
   the app is enough. The problem of the finding is the step's stop line, and the first
   sentence of that line is the fix.
3. `An install before a check of <ID> failed, so the check did not run.`
4. `A check of <ID> was stopped at its time limit.`
5. `A check of <ID> was stopped because it used more memory than the run allows.`
6. `A check of <ID> was stopped by signal <name>.`
7. `A check of <ID> failed with exit status <n>.`, or `failed with no exit status.` when
   the step's record has none.

`<ID>` is the criterion that the step's id names, such as `AC-2` for `ac-2-1`. For an id of
another form, the point has `A check` with no name. The source and the proof of the
finding have the step's id, for Build.

Such a finding closes as fixed when the check succeeds on a later commit, and with `The
lock no longer has this check.` when the step manifest no longer has the step. The second
pass raises no finding of a locked check: the reviewers judge its results, and the finding
of the step's criterion has the cause. A push of a verification
that has as `met` a criterion whose step failed in either pass is refused, see **The
judgement of the criteria** in [The steps before the
session](run-checks.md#the-steps-before-the-session).

qory then sends the verdict as for a review join: `passed` when no blocking finding of
the stage is open, `changes-requested` otherwise, and none when the review session
recorded `changes-requested` or `escalate`. A review session that recorded a verdict and
left no report still gets the findings above, raised and closed, with no finding of a
report.

### A reviewer with no valid report

In a review after Build or after Verify, an expected role with no valid report ends the run,
since Build has nothing to repair. A review session that recorded `changes-requested` or
`escalate` and left no report at all is no such case. qory posts the findings of the round,
with none for the report, sends no verdict and starts no later session. The run closes `failed` with `harness_invalid`
and exit 1, and `fault` in its `dev.qory.run.exited` has the module that provides the role's
agent, or the workflow's module when the compose lists no such agent (see [A fault file of
the harness](run-push.md#a-fault-file-of-the-harness)). With more than one such role, `fault` has the
first one's module. When `from` in `fault` is `qory`, a module of the Qory harness, Qory
Apiary pauses the work item. qory's output and the log of a failed step of kind
`host`, `start session <n>`, have a line for each role:

```text
qory run: Fix the harness's <module> module: Reviewer <role> wrote no report.
```

For a report that qory cannot use, the part after the module has what is wrong with it.

### The cause of a criterion that is not met

The proof of the finding of a criterion that this run's steps have as not met has the
cause, one line each, for Build to act on:

1. For each of the criterion's steps that did not succeed, first pass first, the point of
   its locked check from the list after the table, with `Locked check <step id>` in place of
   `A check of <ID>`, and with ` in the put-back copy` for the second pass. A
   stopped step has its stop line after the point; a step with no result has
   `qory found no result.json for this step.`.
2. When the app of that pass did not start, the line of `<pass>/start.json`: `The app did
   not start.`, with ` for the put-back copy` and ` within its time limit` when they apply,
   its exit status or signal, and its stop line. A step whose stop line is the app's does
   not repeat it.
3. When a step passed in the first pass and failed in the second, the files of
   `second/put-back.json`: the files put back to their base, the binary files, and the
   `.gitattributes` and `.gitmodules` files, one line each. A path of a further repository
   has `in "<repository>"` after it. Each line has at most 50 paths and 1000 characters of
   paths, then `and <n> more`.

The proof has at most 4000 characters, so with many lines the file lists are cut first.
Test counts are not in it: only the harness's run record has them. When the criterion's
finding is open, qory repeats it if its proof is the new one. Otherwise qory closes it as
dismissed with `The cause changed.` and raises a new finding with the new proof.

```
Locked check ac-2-1 failed with exit status 1 in the put-back copy.
Files put back to their base for the put-back copy: "tests/price.test", "spec/total.test" in "example/billing".
Changed binary files: "tests/logo.png".
```

### The list of changed check files

`<qory.step_results>/second/put-back.json` lists what the change does to the check
folders. It is a JSON object with one member, `repositories`: one object for
each entry of `put_back.base` of the step manifest, in that order.

| Member | What it has |
|---|---|
| `repository` | the repository, as written in `put_back.base`: a further repository's path or a change request folder's `name`; absent for the run's repository |
| `base` | the repository's `put_back.base` commit, a full id |
| `commit` | the commit that the steps ran on, a full id |
| `review_copy` | the absolute path of the read-only copy of a further repository at `commit`; absent for the run's repository, whose copy is `qory.review_session.commit_folder`, and for a change request folder, whose copy is its `commit_folder` in `qory.review_session.repositories` |
| `check_folders` | the repository's `put_back.folders`, sorted; `.` is the top folder |
| `folders_above` | the top folder and each folder between it and a check folder, without the check folders, sorted; empty when the top folder is a check folder |
| `files` | the files that differ between `base` and `commit`, in the order of their paths |

`files` has a file when it is in a check folder, or directly in a folder above. A file in
a `read_only` place of a step is left out, and so is every other file. Each entry has:

| Member | What it has |
|---|---|
| `path` | the path from the repository's top folder |
| `status` | `A` for an added file, `M` for a changed one, `D` for a removed one, `T` for one whose type changed, such as a file that became a link. A renamed file is one `D` and one `A` |
| `where` | `check` for a file in a check folder, `above` for a file directly in a folder above |
| `binary` | `true` when the file at `commit` has a NUL byte in its first 8000 bytes, and for a submodule; `false` for a removed file |
| `put_back` | `true` when `where` is `check` and the file is in no `put_back.keep` place: the second pass ran with the file as `base` has it |
| `tree_config` | `true` for a `.gitattributes` in any folder and for `.gitmodules` in the top folder, in any case of letters; absent otherwise |
| `unread` | `true` for each changed link and submodule at `commit`, in the run's repository too: the copies for the reviewers leave both out; absent otherwise |

```json
{"repositories": [
  {"base": "<full id>", "commit": "<full id>",
   "check_folders": ["tests/export"], "folders_above": [".", "tests"],
   "files": [{"path": "tests/export/clock.ts", "status": "M", "where": "check",
              "binary": false, "put_back": true}]},
  {"repository": "example/billing", "base": "<full id>", "commit": "<full id>",
   "review_copy": "/tmp/qory-run-1/review-copy-2-1/commit",
   "check_folders": ["."], "folders_above": [], "files": []}]}
```

A step manifest with no `put_back` has no folder `second` and no such file. A session
before the review does not have the file. When qory cannot make the list or write the
file, the review does not start and the run closes `failed`: `Start the stage again from
the work item in Qory Apiary.` on line 1 and `qory could not list the changed check files
for the reviewers, so the review did not start: <cause>` on line 2, where the cause is
what failed, such as `Repository <name>: git diff failed: ...`. Before the return for a
failed check, line 2 is `qory could not list the changed check files, so the work item was
not returned: <cause>`. A review that reads
another commit than the steps ran on stops with the same line 1 and `The steps before
session 1 ran on commit <id>, and the review reads <id>, so the review did not start`. A
copy of a further repository that fails stops the review as the copy of the run's
repository does, for example with `The session that copies the commit exited with <n>, so
the review did not start`.
