# Commands of a work item

A skill reads its work item and stores what it made with four commands. Each command
works in a run and on a laptop. A wall mounts `qory` at `/qory/qory` and does not add it to
`PATH`, so a skill calls `/qory/qory` in a run with a wall and `qory` on a laptop.

| Command | In a run | Outside a run |
| ------- | -------- | ------------- |
| `qory work-item show` | Prints the work item as JSON. | Prints `.qory/work-item.json`. With no file, exits 3. |
| `qory artifact pull [<type>] [--version <N>]` | Fetches artifacts into the store, under `<type>/<name>/v<N>/`, writes `index.json` there, and prints the store's directory. | Fetches nothing, and says so. |
| `qory artifact push <type> [<file>...] [--name <name>] [--note <text>] [--decision <note id>] [--withdraw]` | Stores the files as one new version, keeps a copy in the store, and prints the version. With `--withdraw` and no files, stores a version with no files that withdraws the name. | Keeps the files, or the record of a withdrawal, in `.qory/artifacts`, and sends nothing. |
| `qory run verdict passed\|changes-requested\|escalate [--points <file>] [--track <id> --track-reason <text>] [--stage <id> --stage-reason <text>]` | Stores the verdict. Qory Apiary acts on it when the run ends. | Prints the verdict and keeps it in `.qory/artifacts/verdict/`. Nothing acts on it. |

`index.json` lists every version of each artifact. It has one line for each artifact, up to
its first version, and one line for each version, so an agent can search the file and read a
part of it.

In a run, the types `questions` and `review-comments` take only the name `main`.

`qory artifact push --withdraw` exits 4 with a fix line, and sends nothing, for a name with no
version, a name whose newest version is already a withdrawal, an upload by a person, a
version that a member approved at a gate, and files given with `--withdraw`.

A run cannot withdraw `questions`, `review-comments`, `verdict` or `proposal`, which Qory
Apiary reads itself, or a type that the process template sets `withdrawable: false` for. In
a run, qory sends that push, Qory Apiary reads the template's artifact types and refuses it
with 422, and qory exits 4 with that refusal. Outside a run, qory refuses those types
itself, writes nothing, reads the template from the factory modules that the checkout
exports, and has no approvals to read.

`escalate` needs `--points <file>`, `changes-requested` takes it, and `passed` takes no
`--points`. The file is a JSON array of 1 to 20 points for a person, in the [verdict
format](../contracts/harness/v1/README.md#the-verdict-format):

```json
[{"text": "The spec does not say which customers see the new price.", "action": "answer", "question": "q4"},
 {"text": "The checks script failed on the spec's links.", "action": "run_again",
  "fix": "Fix the link to /docs/start in the spec."}]
```

A `run_again` point may have `fix`, one line on how a person fixes the point; an
`answer` point has none. A `run_again` point may also have `variables`, the names of 1 to
32 run variables that a check needed and the run did not have, such as `["API_TOKEN"]`,
for a person to set; an `answer` or `go_back` point has none.

`changes-requested` with `--points` takes the same file with `run_again` and `go_back`
points alone: the points are what is wrong or missing for the next round. With a `go_back`
point, the work goes back to the start of its stage where the process allows it; elsewhere
the point counts as `run_again`. A `go_back` point may have `fix`, and has no `question`.
A point with the action `answer` stops the command with exit 2 and `Set the action of each
point of --points to run_again or go_back: changes-requested takes no other.` on line 1 and
the point's number and action on line 2. A `go_back` point with `escalate` stops it with
`Set the action of each point of --points to answer or run_again: escalate takes no other.`
Without `--points`, `changes-requested` has no points.

qory checks the file before it sends or keeps the verdict. A file that breaks a rule
stops the command with exit 2, and the first line of the error is the fix, such as
`Write each point as {text, action}: point 2 has no action.` qory does not check that the
question of an `answer` point is open; push the `questions` artifact with that question
before the verdict.

Any verdict of a session that judges may propose a track for the work item. `--track <id>` is the id of a track
that the gate of the run's stage offers, in lower-case words joined by hyphens, at most 40
characters, and `--track-reason <text>` is the reason, one sentence on one line of 1 to
300 characters. Pass both or neither. qory sends and keeps nothing for a mistake, and line
1 of the error is the fix. A `--track` without `--track-reason`, a `--track-reason` without
`--track`, an id that breaks a rule, and a reason that breaks a rule stop with exit 2:

```text
qory run verdict passed --track small-change --track-reason "The change touches one file."
```

Outside a run, the kept `verdict.json` has the track.

`passed` may pick the stage where a work item in no stage starts. `--stage <id>` is the id
of a stage of the process, `st_` and 10 characters such as `st_0000000001`, and
`--stage-reason <text>` is the reason, in the form of `--track-reason`. Pass both or
neither. qory sends and keeps nothing for a mistake, and line 1 of the error is the fix.
These stop with exit 2:

- `--stage` without `--stage-reason`: `Pass --stage-reason <text> with --stage: a stage
  needs the reason for it.`
- `--stage-reason` without `--stage`: `Pass --stage <id> with --stage-reason: a reason
  needs the stage it is for.`
- a stage with `changes-requested` or `escalate`: `Pass --stage only with passed.`
- an id that is no stage id: `Set --stage to a stage's id, such as st_0000000001.`, with
  the value on line 2.
- a reason that breaks a rule, with the lines of `--track-reason`.

```text
qory run verdict passed --stage st_0000000001 --stage-reason "The code is written; it needs verification."
```

Qory Apiary takes a stage only from the session of a workflow entry with the condition
`feedback: new`, on a work item in no stage. qory does not check either. Outside a run,
the kept `verdict.json` has the stage.

When Qory Apiary refuses the verdict with 422 `invalid_artifact`, `qory run verdict` exits
4. This covers a track that the gate does not offer, a stage that Qory Apiary does not
take, an `answer` point that refers to a
question that is not open, and a verdict that breaks the schema. Line 1 of the error is
the fix, at most 98 characters, and Qory Apiary's text follows on line 2:

```text
✗ Set --track to a track that the gate of the stage offers, or leave out the track flags.
  Set track.id to a track that the gate of Explore offers (fast-track, standard),
  or leave track out of the verdict. The track small-chnge is not offered.
```

For a refusal of the stage, line 1 is `Leave out the stage flags, or set --stage to a stage
of the process.`

`qory artifact push` exits 1 for `invalid_artifact`, as before.

A run from Qory Apiary sets `QORY_RUN_API` to
`http://run-api.qory.invalid/v1/runs/<run id>`. The commands send their requests there
through `HTTP_PROXY`. The gateway signs them, so the run has no key. With the variable
absent, the commands work on the checkout's `.qory` directory.

The store is the folder of a run's artifact files. It is `.qory/artifacts` in the checkout.
In a run that cannot write its checkout, such as a [read run](run-reviews.md#read-workflows), it is
`/tmp/qory-artifacts` in the agent's container, and it ends with the container. `qory
artifact pull` and `qory artifact push` check whether they can write the checkout, so no
setting is needed. In a wall they find the checkout from the folder the run started in, so
a `cd` does not change the store. Under `sysbox-runc`, in a session with nested Docker,
and with no wall, they find it from the working folder. In a run, read the files from the
directory that `qory artifact pull` prints, which is a whole path. Outside a run the store
is `.qory/artifacts`.

`qory artifact pull` fetches the newest version of each output of the stage, and the
version of each input that its gate approved. A type that is both counts as an output. For
any other artifact it fetches the approved version, or the newest when none is approved.
The newest version is the one with the highest number that the artifact index does not
mark `cancelled`: a version that a cancelled run made counts for no stage. An artifact
whose versions are all cancelled gets no directory. `<type>` limits the fetch to one type.
`--version` needs `<type>`, and fetches that version whether or not it is cancelled.

`-` as a file of `qory artifact push` reads one file from standard input. Its name is
`stdin` with the extension of its content, such as `stdin.md`. One version is at most
32 MiB encoded through the run API, about 24 MiB of files, whatever the type's size limit.

`qory artifact push` exits 4, with the type and the limit, for a type that the workspace
does not have, for too many files, and for files over a limit. One version has at most 100
files through the run API, whatever the type's maximum.

`--decision <note id>` sends the id of the person's note that asked for the version, from
the notes that `qory work-item show` prints, as `decision`. `qory artifact push` exits 4
when the run API returns 422 `unknown_decision`: the id is not the id of a person's note
on the run's work item. Outside a run, the store keeps no note and no decision.

In a walled run whose modules declare a push check for the type, the check runs before the
push reaches Qory Apiary (see Push checks in `contracts/harness/v1/README.md`). Beside the
work item's notes in `notes.json`, qory writes the work item's `stage` to `stage.json` in
the check's folder, byte for byte as the run API returned it. When the run API's response
has no `stage`, or a `stage` that is `null`, the folder has no `stage.json`. A check
that does not pass stops the push with 422 `push_check_failed`, and `qory artifact push`
exits 4. `qory artifact push` prints the fix line, such as `Fix each finding below and push
again.`, then `The check for spec failed:` and each finding of the check on a separate line:

```text
✗ Fix each finding below and push again.
  The check for spec failed:
  spec.md: the section Goal is missing
```

Fix the files and push again. A check that did not finish stops the push with 503
`push_check_unavailable`, and `qory artifact push` exits 1 with `Run the push again: the
check before the push did not finish.` qory run writes the cause on its stderr, as `qory
run: the check before a push did not finish, and the push was not stored (503
push_check_unavailable): <cause>`. Neither push stores a version or keeps a copy in the
store. The push step of a write run runs the check of each output's type before it stores
the output's version. A check that does not pass fails the step as when the version is not
stored: the step's line, which ends `the version did not pass the check for <type>; the code
is used`, comes first, then `The check for <type> failed:` and the findings, each a line of
qory run. The run closes `failed` with the end code `outputs_invalid` and the type in
`outputs`.
`qory run verdict` exits 4 for a request over its limit and for 422 `invalid_artifact` too.
`qory work-item show` exits 3 with no work item. These numbers mean a collision and a foreign path on `qory harness`.

`.qory/artifacts/.gitignore` keeps the artifacts out of git, also in a run's checkout,
which has no exclude line for `.qory`. `/tmp/qory-artifacts` has no `.gitignore`, because
it lies outside the checkout. qory makes that folder with mode 700 as the run's user. If
another user owns a folder at that path, or its mode has a group or other bit,
`qory artifact pull` and `qory artifact push` stop with exit 1, and the push sends nothing.
Remove the folder to run the command again. A directory link at `.qory`,
`.qory/artifacts` or `/tmp/qory-artifacts` stops `qory artifact push` with exit 1 before it
sends anything. A directory link further
down stops `qory artifact pull` and a push outside a run with exit 1. In a run, a push has
stored the version by that point, so it keeps no local copy, prints a line on standard
error, and exits 0. A write replaces a link at a file's path, and never follows it.

With a home in the checkout, `qory harness remove` deletes the directory with the rest of
`.qory`. `--runtime` does the same when it removes the last composed runtime.

The client sends a POST once. If the response is lost, the version may be stored: read the
artifact index with `qory artifact pull` before you push again.

A read, such as `qory artifact pull` or `qory work-item show`, is sent again in three cases:

- The connection to the gateway is refused, reset or lost before an answer: qory sends
  the read again every 10 seconds, for at most 60 seconds from its start.
- The gateway answers 503 `unavailable`, after it waited up to 60 seconds for Qory
  Apiary: qory sends the read once more after 10 seconds.
- The answer is 429: qory sends the read again after the answer's `Retry-After`, or after
  1 second with none. When that wait is longer than what is left of the read's 150 seconds,
  the read fails at once.

For any other answer, qory sends the read once. While the gateway or Qory Apiary is
unavailable, or still answers 429, a read fails after at most 150 seconds.

The gateway takes 10 requests of a run at once and 10 a second, and answers 429 past that.
A command sends its first 5 requests with no wait, and then at most 10 a second.

## Hidden characters

qory writes each hidden character in the text it hands to the agent as `<U+XXXX>`: the code
point in at least four upper-case hexadecimal digits, such as `<U+202E>` or `<U+E0041>`. A
hidden character is a control character other than tab and line feed, so a carriage return
is one; a format character other than U+200C and U+200D; and U+2028 and U+2029. A carriage
return before a line feed stays as it is. U+202E shows the text after it reversed, and the
tag characters, such as U+E0041, spell words that no person sees. Qory Apiary keeps the
stored text unchanged.

qory escapes:

- the run's inputs in `inputs.json`, in the inputs folder and in the composed home; the
  member `qory` is as qory writes it. Two member names that differ only by a hidden
  character and its written form, such as `a` with U+202E and `a<U+202E>`, are the same
  name in that file. `qory destination clone` reads the copy in the composed home, so a
  destination's limits, such as 200 characters for a path, apply to the escaped text, and
  a path with a hidden character stops the clone;
- the work item that `qory work-item show` prints;
- what `qory artifact pull` writes: `index.json`, the file names, and the files of each
  version. A `.json` file stays valid JSON;
- the lines of the run API's errors that the commands print, and the file name in the
  errors of a download;
- the message of `qory artifact push --withdraw` for a version that a person uploaded;
- the id of a step and the path of a file in the lines that qory prints for the steps
  before the session (see [The steps before the session](run-checks.md#the-steps-before-the-session)),
  each cut to 30 characters;
- `output_tail`, the last lines of the full suite's output, in `review/suite-<n>.json`.

These stay as they are:

- A pulled file that is not valid UTF-8, or that has a NUL byte, stays as it is, so a hidden
  character in such a file reaches the agent. A text file with one NUL byte is such a file.
  A `.json` file that reads as JSON is escaped also when a string in it is not valid UTF-8.
  In a string of that file with a hidden character, each sequence that is not valid UTF-8
  becomes U+FFFD; a string with no hidden character keeps its bytes.
- A push check gets the run's inputs as they came, and the notes, the stage and the
  artifact index as the run API returned them, because a check is a program that compares
  them byte for byte.

A pulled file with a hidden character is downloaded again on each pull, because its escaped
copy no longer matches the SHA-256 in the index.

## Clone a destination

A read run whose documents contain a harness document and whose inputs list
`destinations`, such as an Explore run, starts with nothing fetched. Each destination has
an `id` and a `target`. The agent reads the list in
`$QORY_HARNESS_HOME/inputs.json` and clones the destinations it needs, inside the run's
session:

```text
/qory/qory destination clone tg_0a1b2c3d4e5f6g7h tg_8j9k0m1n2p3q4r5s
```

qory clones each one at depth 1 into `/tmp/qory-destinations/<system>/<path>`, and prints
one line per id, in the order given: the id and the folder. A destination that this
session cloned before is not cloned again, and its line is the same. The clone goes
through the wall's proxy, which reads with the run's read credential.

qory fetches before the session, as for a run with no `destinations`, in two cases:

- The run's access is `write` or `write-no-push`. qory fetches the target and each read
  target of the documents, reads the run's branch, and runs its push step, which pushes the
  target alone.
- The run's documents contain no harness document. qory fetches the target alone, with no
  read target, since it composes the harness of the target's repository. The setup gets
  that list too, in `QORY_RUN_REPOSITORIES`.

These calls exit 2 and clone nothing, with the fix on line 1:

| Line 1 | When |
| ------ | ---- |
| `Use an id from destinations in the run's inputs: <id> is not one of them.` | The inputs do not list the id. |
| `Clone at most 100 destinations in one session: this call would make clone 101.` | The call would take the session past 100 clones. |
| `Clone only a destination with an address: <id> has none, so it has no repository.` | The destination's target has no address. |
| `Clone only a repository: the address of <id> is not a repository path.` | The address's path is not a path of a repository. |
| `Run qory destination clone inside a run's session: <variable> is not set.` | `QORY_RUN_API` or `QORY_HARNESS_HOME` is not set. |
| `Run qory destination clone only in a run whose inputs list destinations.` | `inputs.json` is missing, or has no `destinations` or an empty list. |

These exit 1. Line 1 of each is the gap that a member reads in Qory Apiary, so it contains
the id and no path of the machine:

| Line 1 | When |
| ------ | ---- |
| `Give the integration access to <id> in Qory Apiary, then click Run Explore again.` | The host returned 401, 403 or 404. Line 2 is `The host returned <status> to the clone.` |
| `qory destination clone: The proxy cannot reach <id>'s host, so nothing was cloned.` | The wall's proxy returned 403 or 407. |
| `Run Explore again later: the clone of <id> failed: <cause>.` | Any other failed clone. The cause contains no URL. |
| `qory destination clone: The machine cannot store <id>, so nothing was cloned.` | A folder of the clone or its `.git` is a link or a file, the clone's folder has files and no clone, or qory cannot make a folder. Line 2 has the path and the cause. When `PATH` has no git, line 2 is `git is not on PATH`. The id is the call's first. For a record of the clones that is not a list of ids, `the clones` stands in place of the id. |
| `qory destination clone: The run's destinations do not match their schema, so nothing was cloned.` | The destinations do not have the shape of the explore inputs. Line 2 has the cause. |
| `qory destination clone: Destination <id> is inside another, so nothing was cloned.` | The path of `<id>` lies inside the path of another destination on the same system, or contains it. Line 2 has both ids. qory clones neither, so no clone lands in another one's folder. |

The count of 100 is per session: the record of the clones is in the session's container.
A `git clone` that the agent runs itself reaches only what the run's read credential
covers, and qory does not count it.
