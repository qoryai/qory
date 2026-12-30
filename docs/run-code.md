# Runs from a run code

## The run key from a run code

A machine that a provisioner creates for one run gets a run code, `qecr_…`, and the
gateway's URL in its start data, in place of the run key: a cloud may keep start data
readable for the machine's life. A run code is valid for 15 minutes and is used once. Give
`qory run` the code in a file, and the gateway:

```sh
qory run --run-code-file /run/qory/run-code --gateway https://gateway.example:8443
```

- `--run-code-file <file>`: read a run code (qecr_…) from <file>, redeem it through
  --gateway for the run's key and documents, and run the workflow they set; the key
  stays in memory.
- `--gateway <https URL>`: the gateway that --run-code-file redeems the code through; the
  run key must be for this gateway.

Each flag needs the other, and neither goes with `--run-key-fd` or `QORY_RUN_KEY`. The file
contains the code, then at most three lines, each once: `registry <host>`, the host of the
pool's registry; `apiary <url>`, the address of the pool's Qory Apiary instance, `https`
or `http` on loopback, a host and an optional port with no user, path, query or
fragment; and `runtimes <folder>`, the pool's runtimes folder, an absolute path. `qory
run pool` writes them, with the `apiary` line only when it writes a `registry` line, and
the run installs its runtime from them, see [The runtime's program](run-runtimes.md#the-runtimes-program). One newline after the
last line is left out.

To give the code on stdin, set `<file>` to `/dev/stdin`, `/dev/fd/0` or `/proc/self/fd/0`.
qory then reads stdin to its end and closes it, as with `--run-key-fd 0`, and the agent's
stdin is empty. Stdin may be a pipe or a regular file. qory reads stdin in the same way
for any other path that qory can open to the file, pipe or device that stdin is, such as
a link to `/dev/stdin`.

qory makes a key pair in memory and sends the code, with a proof under that key, through
the gateway's relay to Qory Apiary, which returns the run's run key, signed. qory verifies
the answer under the server key whose fingerprint is first in the code, and the run key as
the gateway verifies it. The run key must be for the `--gateway` URL: the same host, in
any letter case, and the same port, 443 when the URL has none. The run then goes through
the gateway as a run given `--run-key-fd` does. The run key stays in qory's memory: qory
writes the code, the key pair and the run key to no file, log or record, and no program it
starts receives them. As with `--run-key-fd`, an unwalled run is not stopped for the run
key. `qory run resend` takes no run code: the run key is gone once `qory run` exits.

qory redeems the code last before the run opens, after every check of the flags, of
`forager.yaml` and of the wall: a run that one of these checks stops leaves the code
unused. A `--run-id` is compared with the run key's run when the run opens, after the
redemption, so a `--run-id` that differs uses the code; leave `--run-id` out with
`--run-code-file`. The compose of the harness and the checks of the launch, such as a model
credential in `--env`, come after the run opens, so a failure there comes after the code
is used.

While Qory Apiary does not answer, as in an update, qory sends the code again: when the
gateway cannot be reached or closes the connection, and when it returns 429 or a status of
500 or above itself, with no signature of Qory Apiary's. qory waits 1 second, then twice as
long each time, up to a minute, for 15 minutes in all, and prints one line, `qory run: Qory
Apiary does not answer yet (HTTP <status>); trying again for up to 15 minutes`, with no
status when none came. Each request has the same key pair and a newer timestamp, so Qory
Apiary returns the same run key when an earlier answer was lost.

Each of these errors stops the run before it starts, exit 2:

- `add --gateway <https URL>: --run-code-file redeems the run code through that gateway`
- `add --run-code-file <file>, or leave out --gateway: --gateway is the gateway that a run
  code is redeemed through`
- `leave out --run-key-fd or --run-code-file: a run takes its run key from one of them`,
  and `unset QORY_RUN_KEY, or leave out --run-code-file: …`
- `leave out --gateway: it goes with --run-code-file alone, and this run takes its run key
  from --run-key-fd`, or `… from QORY_RUN_KEY`
- `set --gateway to the gateway's https URL, a host and an optional port: <reason>`
- `set --gateway to a gateway that qory can reach: <error>`, when Forager's check of the
  URL or of its TLS settings fails
- `give --run-code-file a file that qory can read: <file>: <error>`
- `Give --run-code-file a regular file: <file> is not one`, for a named pipe, a device or
  a folder, which qory opens without waiting, unless it is the pipe or device that stdin is
- `Write the run code into <file>: the file is empty`
- `Write the run code, then at most the lines `registry <host>`, `apiary <url>` and
  `runtimes <folder>``, with `The file <file> contains more than that.` on the second line
- `Write a run code (qecr_…) into the file`, with `<file> does not contain an enrolment
  code of Qory Apiary` or `<file> contains the enrolment code of an access key of kind
  <kind>` on the second line
- `ask for a new run code: the redemption returned 401, so the code was used, has expired
  or was cancelled, or it was redeemed with another key first (unauthorized)`
- `ask for a new run code, and give qory run the gateway that the run key is for: the run
  key is for the gateway <host:port>, and --gateway is <host:port>; the code is used`
- Forager's lines that start with `use another run code: `, for a signed response that
  used the code and that qory does not run with: a run key that does not verify, or the
  response of an access key's code
- `update qory, then ask for a new run code: the response to the redemption is of a
  version that this qory does not read; the code is used`

These stop it with exit 1. After the first one the code has expired. After the others it may
be unused, so each fix runs qory again with it:

- `ask for a new run code: Qory Apiary did not answer within 15 minutes`, with `the gateway
  <host:port> returned HTTP <status> to the last redemption` or `the last redemption through
  the gateway <host:port> failed: <error>` on the second line
- `check that --gateway is the run's gateway, then run qory run again within the run
  code's 15 minutes, and ask for a new run code if the redemption then returns 401: the
  redemption through the gateway <host:port> failed: <error>`, when the gateway's
  TLS certificate does not verify: its authority is not trusted, it is for another host
  name, it has expired or is not yet valid, or its key usage does not allow a server
- `check that --gateway is the run's gateway, then run qory run again within the run
  code's 15 minutes, and ask for a new run code if the redemption then returns 401: the
  response to the redemption (HTTP <status>) does not verify under the server key whose
  fingerprint is first in the code (answer_unsigned)`
- `run qory run again within the run code's 15 minutes: Qory Apiary returned 409 to the key
  pair that qory made for the redemption (<code>)`
- `run qory run again later, within the run code's 15 minutes: Qory Apiary returned 429 to
  the redemption, too many attempts with this code (rate_limited)`
- `update qory, then run qory run again within the run code's 15 minutes: Qory Apiary
  returned a signed refusal whose code this qory does not read: <error>`
- `run qory run again within the run code's 15 minutes, and ask for a new run code if the
  redemption then returns 401: qory run stopped before the redemption completed: <cause>`

No error contains the code or the run key.

A starter that shows qory's lines apart from the agent's output sets `QORY_STATUS_FD` to
an open file descriptor above 2, as in `QORY_STATUS_FD=3 qory run … 3>&2 2>&1`. `qory run`
then also writes each of its lines there, one line per write, masked as
[Secret values in qory's lines](run-record.md#secret-values-in-qorys-lines) describes: the lines that
start with `✓`, `✗` or `⚠` and their continuations; every `qory run:` line, Forager's
lines among them; and the last error line, an error of the flags included. Each of these
lines goes there only when qory prints it on stderr too. The output of the programs that
qory starts, the agent and git among them, does not go there. As it starts, before it opens any
file, every qory command removes `QORY_STATUS_FD` from its environment and marks the
descriptor close-on-exec, so no program that it starts receives either. A value that is not a number, is 0, 1 or 2, or is not an
open descriptor gets one line on stderr from `qory run`, which then writes its lines to
stderr only. After a write to the descriptor fails, qory prints one line on stderr and
writes nothing more there; the run goes on. The descriptor works on Linux and macOS only.

### What the run takes from the response

Qory Apiary's signed response to the code contains the run's documents beside the run key:
the step, the domain and the inputs; the `subject`, the run settings, the time limit, the
harness, the workflow and `harness_hidden`; and, for a run that builds the image of its
target, `build`, with the places of the images at a registry. qory runs the step
`workflow`. A run of the step `workflow` runs the workflow that the documents set, whichever workflow of the process Qory Apiary starts, or, with `shared_run` true, the workflow of the answer before the first session. The `subject` is
what the run is for: its `kind`, such as `work_item` or `ticket`, its `id`, and, when
Qory Apiary has them, its `url` and `title`. The documents may also contain a `trigger`,
what started the run, such as `take_in`; qory reads it and changes nothing for it.
The documents of the step `workflow` can also contain `shared_run`, `base_held`, `unfinished_held`,
`session_access` and `type_settings`, the
settings of the workspace type, whose schema the workspace type's `process.yaml` registers.
With `full_suite` true in `type_settings`, the session runs the full test suite when it
ends, see [The full suite](run-checks.md#the-full-suite). With `shared_run` true, the run has more than
one session, see [A run of several sessions](#a-run-of-several-sessions). With `base_held`
true, qory merges no base before the first session, see [The merge of the
base](#the-merge-of-the-base). With `unfinished_held` true, qory pushes no unfinished work, see
[The push step of a write run](run-push.md#the-push-step-of-a-write-run). `session_access` lowers the first session alone, see [Read
workflows](run-reviews.md#read-workflows). qory checks no
member of `type_settings`: Qory Apiary checks them against that schema when it writes the
documents.
qory checks the documents as the run contract's `documents.schema.json`, and, for a
subject of the kind `work_item`, checks that `inputs.domain` and `inputs.work_item.id`
match the domain and the subject's `id`. qory does not read a member that the schema
does not define, and matches each member's name by exact case, so `Workflow` is not
`workflow`. When the documents' `must_understand` lists a member that qory does not read,
the run stops as it does for documents that break the schema. Only a run whose subject has the kind
`work_item` works on a branch, the documents' `write_place.ref`. A run that writes and pushes is
for a work item: with a subject of another kind, a run whose documents and workflow both
have the access `write` stops in the compose step, before the image, the setup and the
session, with exit 2 and `qory run: Start the workflow <name> from a work item in Qory
Apiary.`, then `This run is for a <kind>, and the workflow writes only for a work item.`
indented by two spaces. A run at `read` or `write-no-push` goes on for a subject of any
kind. Then a run of the step `workflow`:

- composes the harness that the documents contain, or, when they contain none, the
  checkout's `qory.yaml` or `harness.yaml`, through the run's stack proxy (see [The run's
  harness](#the-runs-harness));
- when `harness_hidden` is `true`, composes a home that contains no link, and has
  Forager mask text that matches the home's files in the session's log and events
  (see [A hidden harness](#a-hidden-harness));
- runs the runtime of `run_settings.runtime`, composed with the model, the effort and the
  tiers the run settings set, as
  `--model`, `--effort`, `--tier` and `--tier-effort` set them;
- writes the inputs to `inputs.json`, mode 0600, in a folder `in/`, mode 0700, of a new
  folder `qory-inputs-<n>` in qory's temporary folder (see [qory's temporary
  folder](run-checks.md#qorys-temporary-folder)), which qory removes when the run ends. Behind a wall, `in/` is mounted
  read-only at the same path. The file has the inputs' members, with each hidden character
  in their text written as `<U+XXXX>` (see [Hidden characters](run-work-item.md#hidden-characters)), then one
  member that qory adds once the harness is composed, `qory`:
  `{"run_id": "…", "harness_extensions": {…}, "commands": {…}, "fetch": […],
  "install": "…", "outbox": "…", "start_commits": […], "start_artifacts": "…", "agent_variables": […],
  "session_env": "…", "credential_variables": […], "runtime": "…", "model": "…",
  "agent_models": {…}, "parsers_path": "…", "code_grammars": "…",
  "key_shapes": "key-shapes.json", "branch_base": {…},
  "workflow": {"judges": true, "name": "…", "module": "…"}}`. `run_id` is the id of the run,
  the same as `QORY_RUN_ID`, the variable that Forager gives each session with the run's id.
  `harness_extensions` is the
  harness report's `extensions`, or `{}` when the harness has none. `commands` is the
  `commands` section of the checkout's `qory.yaml` or `harness.yaml`, with only the keys it
  sets, such as `{"install": "pnpm install --frozen-lockfile", "test": "pnpm test"}`, or `{}`
  when it sets none (see [The full suite](run-checks.md#the-full-suite)). `fetch` is the `fetch` commands
  of the composed modules, in compose order, or `[]` when no module declares one; the
  harness runs them at the start of the session, and qory in the full suite. `install` is the
  `commands.install` line of the same file. The harness runs it in the agent's container once
  per session, before its first check; any install line works, a plain `pip install -r
  requirements.txt` included. `install` is `""` when the file sets none. `outbox` is the
  absolute path of the session's outbox as the session sees it, left out for a run with no
  outbox. Beside `inputs.json`, qory writes `outputs.json`, mode 0600: the outputs of the
  work item's stage, or `[]` for none and for a run with no run API (see [The outputs of a
  session](run-push.md#the-outputs-of-a-session)).
  `start_commits` has, for each repository of the run's branch that the run may push,
  `{"path": <the repository's folder, absolute, as the session sees it>, "commit": <the
  commit the session starts at>}`, and for each read target `{"path": …, "commit": <the commit the run fetched>,
  "read_only": true}`, which the push and its checks skip; it is `[]` for a run with no
  branch. A run whose documents list `change_requests` also has `change_requests`, one entry
  per change request (see [Work on a person's change
  request](#work-on-a-persons-change-request)). A session of a workflow with steps before it also has `step_results`, the folder
  of their results (see [The steps before the
  session](run-checks.md#the-steps-before-the-session)), and so has the review session after it in a
  run at `write-no-push` (see [A review after Verify](run-reviews.md#a-review-after-verify)). A later
  session whose workflow's start hooks ran at session 1 has `start_hooks`, one entry per hook:
  `{"workflow": "verify-implementation", "point": "before-matrix", "hook": "matrix.sh", "state":
  "red", "file": "start-hooks/0.json"}`, with `state` `green` or `red`. `file` is the hook's
  record, relative to the folder of that `inputs.json`: qory writes the folder `start-hooks`
  beside each `inputs.json` that lists it, in `in/` and in the home (see [Hooks between
  sessions](run-checks.md#hooks-between-sessions)). A session after an enrich hook that wrote notes has
  `hook_notes`, one entry per notes file: `{"point": "after-implementation", "hook":
  "context.sh", "file": "hook-notes/1-0.md"}`, with the folder `hook-notes` beside the
  `inputs.json` (see [The notes of enrich hooks](run-checks.md#the-notes-of-enrich-hooks)). The session
  of an agent hook also has `hook_session` (see [Agent hooks](run-checks.md#agent-hooks)).
  `start_artifacts` is the folder of the session's launch snapshot, `<in>/start-artifacts`
  (see [The scope check before the push](run-push.md#the-scope-check-before-the-push)).
  `agent_variables` is the variables, sorted, that
  any runtime with a descriptor in Forager's `runtimes.json` sets to mark a process as run
  by an agent, such as `CLAUDECODE`, or `[]` when none sets any. `session_env` is the path,
  as the session sees it, of Forager's file of the session's environment:
  `/qory/session-env.json` behind a wall, `session-env.json` in the run's directory without
  one. Every copy of `inputs.json` has the same value. `credential_variables` is the list of
  the variables that hold a credential: those that the descriptor of the session's runtime
  lists for its credentials, the entries of `credential_variables` of `forager.yaml`, and
  the names in `session_secrets` of the run configuration from Qory Apiary, each once,
  sorted, and `[]` for none; an entry may be a prefix that ends in `*`. `runtime` is the
  session's runtime, such as `claude`. `model` is the model of the session, the one that
  the compose writes into the runtime's settings; it is absent when the harness sets none.
  `agent_models` has, for each agent whose tier has a model that the session's runtime
  writes into the agent, the agent's name and that model, such as `{"planner":
  "claude-opus-5-5"}`, or `{}` for none (see [Tiers](harness.md#tiers)). An agent whose
  file sets a model id itself is not in it. In the session of an agent hook, `model` is the
  model that the hook's home gives the agent, when it gives one. `parsers_path` is
  `/opt/qory/parsers/node_modules`, the folder of the parser packages in the `agent` image,
  and `code_grammars` is `/opt/qory/parsers/grammars`, the folder of its grammars (see
  [Qory's images](run.md#qorys-images)).
  `key_shapes` is `key-shapes.json`, the file in the composed home with the key shapes that
  `mask.shapes` of `forager.yaml` adds; it is absent when the file adds none (see [Key shapes
  and credential names](run-settings.md#key-shapes-and-credential-names)). `process`, `trigger` and
  `started_by` are those of the run documents, or of the next-session answer when it has them.
  `branch_base` is `{"commit": <id>, "tree": <id>}`:
  the commit where the work branch was cut from the target's history, and its tree id. qory
  computes it before any session. After a merge of the base that has no conflict, or that
  finds the base's head in the work branch's history already, it is the base's head (see [The
  merge of the base](#the-merge-of-the-base)). It is absent for a run with no branch and with no or
  several merge bases. If qory cannot read that commit, or reading the history takes longer
  than 60 seconds, `branch_base` is absent and the run goes on, with the line `qory run:
  inputs.json has no qory.branch_base; the run goes on.`, then a line indented by two spaces
  that starts with `Cause:` and has either `qory could not read the commit where the work
  branch was cut: <git line>` or `the read of the history of the work branch took longer
  than 60 seconds`. `merge_start` is the full id of the merge-start commit of the last merge
  of the base that had conflicts, and `unfinished_merge_commits` the full ids, oldest first,
  of the commits that qory made of a session that left conflict markers of that merge, such
  as `"merge_start": "3f9c…", "unfinished_merge_commits": ["a17e…"]`. Both are absent before
  a merge with conflicts and after qory aborts one, and `unfinished_merge_commits` is absent
  with no such commit. [The merge of the base](#the-merge-of-the-base) has the rule by which
  a scope check measures each commit with these ids. `workflow` is the
  session's workflow and the
  values of its entry in the composed stack's `workflows` table that the harness reads:
  `name` is the workflow of the session, and `judges` is `false` when the entry has `judges:
  false`, and `true` when the entry has `judges: true`, has no `judges`, or is missing.
  `module` is the module of the workflow's skill or command in the session's compose: of
  `workflow-<name>` before `<name>`, and of a skill before a command. A session writes it
  into a fault file (see [A fault file of the harness](run-push.md#a-fault-file-of-the-harness)). A
  run with no run code has a `workflow` member only when its prompt, the arguments after
  `--`, starts with the skill or command `workflow-<name>` or `<name>` of a workflow
  `<name>` in the composed stack's `workflows` table, in the form of the runtime's headless
  start or as a person types it, with or without Claude Code's plugin prefix. For example,
  `qory run -- /workflow-write-acceptance-checks 123` gets `{"judges": …, "name":
  "write-acceptance-checks", "module": …}`. Only the first command of the prompt counts. qory also reads
  the command after the runtime's flags, such as `qory run -- --model opus /workflow-x 123`.
  Still, put the command first after `--` (after `exec` for Codex; for
  OpenCode, pass `--command <name>`) and the runtime's flags after it, such as
  `qory run -- /workflow-x 123 --model opus`. Three kinds of flag before the command
  leave the run with no `workflow` member: a flag that takes several words, such
  as `--add-dir a b` for Claude Code, also takes a command right after them; a
  flag whose value is optional, such as `--resume` for Claude Code, takes a command
  right after it as its value; and qory reads a flag that it does not know as a
  flag with no value, so the flag's value counts as the prompt. A run on a runtime
  with no headless start, or whose prompt starts with no command or with a command
  of no workflow in the table, has no `workflow` member, and goes on.
  `runtime_limits` has `inactivity_ms`, `session.run.inactivity` of `forager.yaml` in
  milliseconds (see [The inactivity limit](run-settings.md#the-inactivity-limit)), and
  `shell_call_max_ms` and `background_calls`, the `limits` of the session's runtime in its
  Forager descriptor, such as `{"shell_call_max_ms": 3600000, "background_calls": true}`
  for Claude Code. Each member is absent when it is not set, and `runtime_limits` is
  absent when none is. A later session of a run of several sessions has `previous_session`, how
  the session before it ended, such as `{"number": 1,
  "workflow": "verify-implementation", "state": "ran", "stop": null, "exit": null, "signal": 15,
  "timed_out": true, "limit": "inactivity", "ms": 1834000}`. `exit` is the runtime's exit
  status, or `null` when a signal ended it, and `signal` that signal's number on this
  machine. `timed_out` is `true` when a limit stopped the session, and `limit` says which:
  `inactivity`, `run` for the session's time limit, or `null`. `ms` is how long the session
  ran. Session 1 has no `previous_session`. Session 1
  writes the file after the branch switch and the setup, so its start commits are those the
  agent starts at; a later session writes it before it starts, with the commits that the
  last push landed. A walled session whose `--mount` or `wall.mounts` is at or inside
  `in/` stops before its setup: for a run from a run code with `machine_setup_invalid`
  and `qory run: A wall mount is at or inside the read-only inputs folder, so the
  session did not start.`, for a run with a run key with `qory run: Remove the
  mount at or inside the read-only inputs folder from wall.mounts or --mount.`;
  the mount and `in/` follow on two lines. A launch snapshot whose fetch fails
  stops the session with `run_api_failed` and `qory run: The fetch of the session's start
  artifacts failed, so the agent did not start.`, with the cause on the next line. A launch
  snapshot whose folders on this machine cannot be removed, made or copied stops the session
  with `machine_setup_invalid` and `qory run: copying the session's start artifacts on this
  machine failed, so the agent did not start.`, with the cause on the next line. The
  workflow reads them from the path after its name in the prompt, and a push check gets the
  same path after `--inputs`, at a copy that has the inputs as they came (see Push checks in
  `contracts/harness/v1/README.md`). qory
  also writes the session's file, with its escapes, to `inputs.json` in the composed home,
  mode 0644, so the harness's hooks read it as `$QORY_HARNESS_HOME/inputs.json`, and
  `outputs.json` beside it, mode 0644, with the bytes of `outputs.json` in `in/`. When
  `forager.yaml` adds key shapes, qory writes `key-shapes.json` beside that copy, mode 0444.
  In a home from `--home` or `harness.home`, and in an unwalled run's `.qory/harness`, qory
  removes those files when the run ends, also after a failure or a stop; a home for that
  run alone goes as a whole. A `key-shapes.json` already in a home from `--home` or
  `harness.home` stops the run before the session, as an `inputs.json` there does: `The
  run's home has key-shapes.json, where qory writes the run's files.`, and for a person's
  run `Remove key-shapes.json from the harness home, then run the command again.` While a
  person's run without a wall, or one with `--home` or `harness.home`, is open, `qory
  harness compose --check` reports `inputs.json extra` and `outputs.json extra`, and
  `key-shapes.json extra` when the run wrote that file, and exits
  6. It passes again when the run ends. After a run that was killed, it reports the files
  until the next `qory harness compose` or `qory harness remove`. A run with a run key and
  no run code gets the same
  `inputs.json`, with the member `qory` alone, since it has no inputs: `{"qory": {"run_id": "…",
  "harness_extensions": {…}, "commands": {…}, "start_commits": […], "start_artifacts": "…",
  "agent_variables": […], "session_env": "…", "credential_variables": […], "runtime": "…",
  "model": "…", "agent_models": {…}, "parsers_path": "…", "code_grammars": "…",
  "key_shapes": "key-shapes.json"}}`
  in `in/` (read-only behind a wall), in the composed home, and after `--inputs` of its push
  checks, with `key_shapes` only when `forager.yaml` adds key shapes, and `outputs.json`
  with `[]` beside it in `in/` and in the composed home. A run
  with neither a run code nor a run key, also one that registers itself
  through `gateway.server.via`, gets the file with the member `qory` alone in the composed
  home only, the run's id as its `run_id`, `[]` as its `start_commits`, `""` as its
  `start_artifacts`, the same `agent_variables` and `session_env` as any run, its
  `credential_variables`, `runtime`, `model`, `agent_models`, `parsers_path` and
  `code_grammars`,
  `key_shapes` when `forager.yaml` adds key shapes, `qory.outbox` when its harness has a
  submit program (see [The submit program](run-push.md#the-submit-program)) and the run has an outbox,
  and `qory.workflow` when its prompt starts with the command of a workflow of the table;
  qory adds no path of the file to its prompt, and its push checks get it after `--inputs`.
  Beside it, in the composed home, qory writes `outputs.json` with `[]`.
  The compose replaces the home, so it deletes an `inputs.json` or `outputs.json` that is
  already there. Inputs that have a member `qory` stop the
  run before it opens, with exit 1: `remove the input qory: qory adds that member to
  inputs.json; the code is used`, and so do inputs that are not a JSON object: `ask Qory
  Apiary's instance admin: the run code's inputs are not a JSON object; the code is used`;
- starts the runtime with its headless start: the arguments that run one prompt with no
  terminal, write the session's output to stdout and exit. The prompt invokes the
  first of these that the runtime can start: the skill `workflow-<workflow>`, the command
  `workflow-<workflow>`, the skill `<workflow>`, the command `<workflow>`. A plain name
  works, and when a harness ships both names, the prefixed one runs. The prompt uses the
  name the runtime registers the entry under, with `<in>/inputs.json` after it. Each
  runtime's start, after its launch's arguments:

  | Runtime | Headless start | Invokes |
  |---|---|---|
  | `claude` | `--output-format stream-json --verbose --add-dir <in> -p "/<name> <in>/inputs.json"`, where `<name>` is such as `harness:workflow-hello` | a skill or a command |
  | `codex` | `exec --json --skip-git-repo-check --add-dir <in> "$<name> <in>/inputs.json"` | a skill |

  A run from a run code runs only on `claude` and `codex`: the runtimes that have a
  descriptor in Forager's `runtimes.json` and that qory installs. `gemini`, `opencode`
  and `cursor` have neither, and `amp`, `copilot`, `goose` and `any` have no headless
  start. Behind a wall, `codex exec` also gets `--sandbox
  danger-full-access` right after `exec`: in the wall every other sandbox mode of Codex
  fails before it runs a command, and the wall is the limit of what the agent changes.
  `--config approval_policy="never"` follows it: without it, Codex since 0.174.0 refuses each
  patch, and each command that no rule allows, in an untrusted folder, since `codex exec` has
  nobody to ask for approval. qory adds neither when an argument before `--`, before `exec` or
  after it, bypasses the sandbox (`--yolo`, `--dangerously-bypass-approvals-and-sandbox`), or is
  `--approve-for-me` or `--not-so-yolo`, which Codex refuses beside `--sandbox`. With an
  argument that sets a sandbox mode (`--sandbox`, `-s`, `-s<mode>`), qory adds only
  `approval_policy`.
  Behind a wall, the prompt mentions the skill by its path,
  `[$<name>](/var/lib/qory-codex-home/skills/<name>/SKILL.md) <in>/inputs.json`. Codex
  selects a skill mentioned by its path by that path alone, so it starts the harness's
  skill and not a skill of the repository with the same name; a bare `$<name>` selects
  the first enabled skill of that name, and a repository's skill comes first. A prompt
  whose `$<name>` is no skill of the composed harness, such as `$HOME is unset`, stays
  as given;
- reads `deliver` of the documents, the type and the `send` of each artifact that the run
  delivers, which the push step takes from there alone. For a run whose level is `write`
  (see [Read workflows](run-reviews.md#read-workflows)), qory compares it with `deliver` of the artifact types of the first module of the composed
  harness, in stack order, that has a `process.yaml`. In the compose step, qory prints one
  line for each type whose `send` differs, in the documents' order and then the harness's,
  with the type cut to 19 characters: `qory run: deliver: pull-request at end_of_run from the
  documents; harness has after_gate`, `qory run: deliver: pull-request at end_of_run from
  the documents; harness has none`, or `qory run: deliver: no pull-request from the
  documents; harness has after_gate`. A run whose level is not `write` prints no such
  line;
- takes its time limit as [Time limits](run-settings.md#time-limits) says.

So the command line sets none of these. After the redemption, qory prints `qory run: the
run <run id> starts the workflow <workflow> of the workspace's harness on claude` for a
run whose documents contain a harness, or `… of the checkout's harness on claude` for one
whose documents contain none.

When the composed harness has no skill or command under either name, the run stops
before the agent starts, exit 1, and qory closes the run `failed` with the reason
`workflow_not_in_harness`, in place of `no_session`:

```
add a <kind> workflow-<workflow> to <harness>, or set another workflow in Qory Apiary: the composed harness has no skill or command workflow-<workflow> or <workflow> (workflow_not_in_harness); the code is used
```

`<kind>` is `skill`, the kind that `claude` and `codex`, the runtimes a run code runs
on, run from a headless start. `<harness>` is `the workspace's harness` for a run whose
documents contain a harness. For one whose documents contain none, it is `the checkout's
harness`, with the `path` of the target's `address` after it when the documents have a
target with an address: `the checkout's harness in the repository <path>` when the
address's `system` is `QORY_RUN_SYSTEM`, and `the checkout's harness for the target
<path>` on any other system. A workflow whose skill or command
the runtime runs by no name from a headless start closes the run with `no_session`.

A run sees the checkout read-only when `access` in its documents is `read`, or when
`workflows` of the stack declares its workflow's access as `read`. Such a run with no
wall or with `wall.setup: inside` stops after the compose, exit 1, and qory closes it
`failed` with `read_needs_wall` or `read_needs_setup_outside`. It gets no Docker daemon,
also on an image with Docker. A writable mount that contains the checkout, lies inside it
or links to it also stops the run, later, and the agent does not start. qory removes the
setup container of such a run before the agent starts, and closes the run `failed` with
`read_needs_setup_removed` when the removal fails. Any other run from a run code may write
the checkout: with no wall it stops after the compose, exit 1, and qory closes it `failed`
with `write_needs_wall`. A session has the lower of the two accesses, in the order `read`,
`write-no-push`, `write`, and `session_access` can lower it further. See [Read workflows](run-reviews.md#read-workflows). In a run of several sessions
that writes, one session can have `read` and the others can write (see [A reading session in a
run that writes](run-reviews.md#a-reading-session-in-a-run-that-writes)).

A target in the documents is one of an adapter's collections, `collection`, and, when the
place has one, its `address`: the host name, `system`, and the `path` on it. Of the
target, qory reads only the address: for the fetch, and for the `<harness>` of the
`workflow_not_in_harness` line. A target with no address, such as a place that is not on
a host, is not fetched.

The documents' `read_targets` are the places that the run only reads. qory fetches the
repository of each one with an address under `.qory/repositories/<path>`, after the
target's, and never pushes it. qory does not read `QORY_RUN_REPOSITORIES` for a run from a
run code. The read targets follow these rules:

- A read target with no address is not fetched, and the run goes on.
- A repository that the documents list twice, under two collections or as the target too,
  is fetched once.
- A read target on another host than `QORY_RUN_SYSTEM`, or of another owner than the first
  repository on a host with `same_owner_reads`, such as github.com, stops the run before
  any fetch, and so does a read target inside another.
- With read targets and no target on `QORY_RUN_SYSTEM`, the working folder gets no
  repository: each read target goes under `.qory/repositories`, the working folder stays an
  empty repository, and the run pushes nothing. A working folder with files stops the run
  with `The working folder contains files, so the run did not start; the code is used`, or
  `The working folder has files and no .git, so the run did not start; the code is used`
  when it has no `.git`.
- A run with no `QORY_RUN_SYSTEM`, such as one of a workspace that is not a software
  factory, fetches no read target: its read targets are places in another system, and the
  run goes on.
- The setup container gets the list in `QORY_RUN_REPOSITORIES`: the target first, then
  the read targets. `qory run prepare` takes a list of up to 4220 bytes, a target and 20
  read targets of 200 characters each. A longer list stops the setup with `The run's
  repository list is longer than 4220 bytes, so the setup did not start`.

The documents of a run with a target may set `target_version`: the version at which Qory
Apiary checked the target for a harness file. When the `system` of the target's address
is `QORY_RUN_SYSTEM`, the target is the run's repository, in the working folder. qory
fetches that repository at the version, which must be a full commit id, by its id, in
place of the head of its default branch. The fetch goes through the run's gateway at
depth one, and the working folder is on a local branch with the default branch's name,
at that commit, with no upstream, so a bare `git push` or `git pull` has no upstream to
use. The fetch line shows the commit: `qory run: fetched example-org/shop at
4b8e2f1a9c7d in 1.4s`. When the documents contain no harness document, the compose reads
the checkout's `qory.yaml` or `harness.yaml` as that commit has it. The read targets are
fetched at the head of their default branches, or at the commit that the version of the
work item's branch lists for one.

When the target has no address, its address is on another system than
`QORY_RUN_SYSTEM`, or `QORY_RUN_SYSTEM` is not set, qory does not use `target_version`.

A run whose documents have `access: read` starts at `target_version`, the head of the
target's default branch, and has no work branch: it reads no commit of the work item's
branch. The exception is a work item taken in from a person's change request, which the
documents list for the working folder: the run starts at the head of that change request's
branch (see [Work on a person's change request](#work-on-a-persons-change-request)). The
documents' access decides this, not the workflow's: a review session or a reading session of
a run that writes reads the work branch.

Any other run of a work item at a `target_version` of a target on `QORY_RUN_SYSTEM` works on
the branch `write_place.ref` of the documents. Such a run with no `write_place.ref`
stops before the fetch. A ref that is no branch name, does not start with `qory/`, or is the
default branch or a `base_ref` stops the fetch with `qory run: Ask the instance admin of Qory
Apiary to fix write_place:`, then the cause. The start line of each session ends with its
`process` and what started it.

qory reads the work item and its artifacts through the run API
before the fetch. A read that fails at the run API, with an error status, no answer or an
answer that is not the run API's, stops the run before the agent starts and closes it `failed`
with the end code `run_api_failed`. A 404 with no error code at the read of the work item is a
server with the feature `workflow_model` off: the run then reads nothing and goes on. qory picks
the commit the run starts at in the target's repository, the start commit, from the artifact
of the target's collection: the artifact that a delivered output of the target goes to, `t-`
and the first 32 lower-case hexadecimal digits of the SHA-256 of the target's `collection`
(see [Outputs](../contracts/harness/v1/README.md#outputs)):

1. The newest version that the work item's stage wrote, even when another stage wrote a
   newer version.
2. Else, the version that a gate approved.
3. Else, the checkout at `target_version`: the run creates the branch there.

A version with a later withdrawal of its artifact that is not cancelled does not count.

When the documents have `deliver`, each step reads the artifacts that have that name and a
type that `deliver` lists: a version of another type that a session stored under that name is
no start and confirms no commit. With no `deliver`, each step reads the artifacts of all types
that have that name. Step 1 comes first: a
version of the stage in one type wins over an approved version in another type, whatever their
times. The newest version in step 1 is the one with the highest number among the versions of
the stage that the artifact index does not mark `cancelled`: a version that a cancelled run
made counts for no stage. When the stage has no version, when every version of the stage is
cancelled, and when a withdrawal follows each, step 1 finds none. When several types have a
version for a step, the version with the latest time wins.

The start commit is the newest commit that the run which wrote the version pushed to the
write place, from `pushed_commits` in the response to `GET /work-item`, and that a
version of that run confirms: the version's file, or the file of another version of the same
run, has exactly one top-level `reference` whose `collection` is the target's and whose
`address.path` is that commit. A version with a later withdrawal of its artifact that is not
cancelled confirms no commit. A file that qory cannot download stops the run before the
fetch: qory does not start at an older commit while a file that may confirm a newer one is
unread. qory checks the run's commits newest first. A newer commit of
that run that no version confirms, such as one that a later session of a shared run pushed
before it failed, counts as a cancelled run's commit: the run does not move to it, and the
push replaces it with a lease, unless a commit of a run that nobody cancelled lies between the
start commit and it, except the commits that count as a cancelled run's (see [The head
check](run-push.md#the-head-check)). When no version of the run confirms a commit that the run pushed
there, as for a run that changed nothing on a branch that an earlier run pushed, the start
is the newest commit that another run, not cancelled, pushed there and that a version of
the run confirms. The run's own commits there, and that other run's newer ones, then count
as a cancelled run's. A read target starts at the commit that the
version lists for its repository, and at the head of its default branch when the version
lists none.

Then the run moves to the newest commit that an earlier run pushed to the write place, when
a person did not cancel that run and the commit descends from the start commit. qory reads
these commits from `pushed_commits` in the response to `GET /work-item`, which lists each
commit of the work item's earlier runs, ordered by run number and then by push order, with
the place it moved, and marks the commits of cancelled runs. A commit of a cancelled run, and a commit that does not descend from the
version's commit, moves the run nowhere. With no version's commit, the run moves to the newest
pushed commit even when it does not descend from `target_version`: a run that merges the base
first brings main in (see [The merge of the base](#the-merge-of-the-base)).

The same rule holds for a run whose start version is the one that a gate approved (step 2),
whatever the stage of the run that pushed the commit: after Build's version is approved, a
run at Verify moves to a commit that an earlier run at Verify pushed, and to one that an
update from the base pushed.

Step 2 is for a run whose stage has no version that counts: a stage that wrote none, such as
Verify, and a stage whose versions are all cancelled or followed by a withdrawal, even Build.
A work item in no stage is the same. When no version is approved, or the approved version
does not count, the run starts at the checkout at `target_version` (step 3) and moves as the
rule above says.

When the run stays at a version's commit below a commit that another run pushed, its push
fails with the end code
`push_head_changed`, because the branch at the forge is at that commit. The push replaces a
head with a lease only when a person cancelled the run that pushed it, or when the run which
wrote the approved version pushed it and no version confirms it. The lease push never drops a
commit of a run that nobody cancelled, except the commits that count as a cancelled run's:
neither one above the start commit nor one on a side branch that the head merged. See [The
head check](run-push.md#the-head-check).

qory composes the harness at `target_version`, with the read targets at the heads of their
default branches, before it checks out the work item's branch. A read target whose version
lists a commit moves to that commit then. When the documents contain
no harness document, the compose reads the checkout's `qory.yaml` or `harness.yaml`, the
modules it lists by a path and every file of those modules as `target_version` has them.
It reads `harness.extensions`, such as `command_limits_minutes`, the `qory` version
requirement, the `worktree` section and `harness.tiers` at the same commit. A commit on the
work item's branch, such as one that a run pushed, changes none of these for the next run
of the work item. The commit reaches a run's harness after you merge the branch into the
target's default branch, the branch that its `HEAD` points to. Qory Apiary reads
`target_version` there, so the next run's `target_version` contains the commit.

A later session of a run whose documents set `shared_run`, or of a walled Codex run from a
run code, reads the same commit, never the checkout, which the sessions before could change,
`.git` included. When the documents of such a run contain no harness document, qory copies
`target_version` from the checkout into the run directory in the fetch step, before any
process of the run starts: a git folder with that commit, its tree and its files alone, each
object hashed again. Before session 2, qory checks the commit out from that copy into a
folder of the run directory, which no mount of a walled run reaches, and every later session
composes the checkout's `qory.yaml` or `harness.yaml` and its path modules from that folder.
It does not check the hooks' programs again: session 1 composed the same file and checked
them in `target_version`, the commit that every session's hooks read them from. qory
copies each read target that the fetch cloned under `.qory/repositories` the same way, at
the commit that the fetch cloned, and checks it out at the same place in that folder. A path
module in a read target's folder, such as `.qory/repositories/acme/lib/modules/lib`, is then
found by every later session at that commit, and a change that a session made there reaches
no later session. qory copies every read target, with a module in it or not, in the fetch
step, so each copy takes time from the 30 minutes of session 1's setup limit and space in
the run directory. A read target with no commit, an empty repository, has no file to copy.
The rules of a run given a run key hold for that folder: a module or a link of the commit
that points outside it is refused, and so is a harness file in a folder above the
repository.
The git modules come from the run's sources at the commits of session 1's compose, and a
change that a session made to `qory.yaml` or to a module on the branch reaches no later
session of the run. Every git of the copy and the checkout runs with no system or global
configuration, no hook, no attribute file outside the repository, and no fetch of a missing
object. The checkout uses the `.gitattributes` of the commit with an empty git
configuration: line-end attributes such as `eol=crlf` apply, and no filter runs. A file
that Git LFS or another filter stores gets the bytes that git stores. Session 1 reads the
files that the fetch checked out with this machine's git configuration, so a filter or
`core.autocrlf` set there can make a harness file of session 1 differ from the later
sessions'.

The fetch step also fetches each repository's commit by id, at depth 1. In the run's
repository, it then fetches the branch's history down to its base, 100 commits at a time
and at most 2000, so each commit of the branch is in the working folder. After the compose,
qory checks out the branch with no request to a remote: at the commit in the version, or
where the fetch left a repository with no entry in the version. The working folder then
has the commit's files. qory leaves the ref `refs/qory/target-version` at the target
version, so a file that the branch removed stays out when the run starts from an image's
copy.

A run stops before the agent starts when:

- no run pushed a commit to the target, the version's file is not one JSON object of at
  most 786432 bytes, or no version of that run has one top-level reference to any commit
  that it or another run, not cancelled, pushed to the target;
- the approved version is not in the artifact's index;
- the work item's list of pushed commits has a value that is not a full commit id;
- a commit is not on its repository;
- the fetch of the work branch's history fails;
- the target's commit has another `.qory` than `target_version`;
- git does not check out a commit.

Each of these lines stops the run, exit 1. `<c>` is a commit's first 12 characters, and
`<git line>` is the line that git wrote:

- `Report this run to the instance admin of Qory Apiary.`, then a line indented by two
  spaces: `The list of pushed commits has <value>, which is not a full commit id, so the run
  did not start; the code is used`
- `Report the run to the instance admin of Qory Apiary: no start found; the code is used`,
  then one of these lines indented by two spaces, where `<type>` is the artifact's type:
  - `Version <n> of the artifact <type>, from run <run id>, has no pushed commit on
    <system>/<path>.`
  - `Version <n> of the artifact <type> has no one JSON file of at most 786432 bytes.`
  - `Version <n> of the artifact <type> has <count> top-level references to commit <c> of
    <system>/<path>, not 1.`, where `<c>` is the newest commit that the run pushed to the
    target
  - `The approved version of the artifact <type> is not in the artifact's index.`
- `The version that the run starts from has commit <c>, which is not a commit on
  <path> on <system>, so the run did not start; the code is used`, then a line indented
  by two spaces: `The fetch through the run's gateway failed: <git line>`
- `Restore branch <ref> to commit <c>, then start the stage again; the code is used`, then
  a line indented by two spaces: `An earlier run pushed that commit to <path> on <system>,
  and it is no longer there.`
- `The version that the run starts from has <value> for <path>, which is not a commit, so
  the run did not start; the code is used`
- `Commit <c> of <ref> has a .qory folder that differs from the one at target version <c>,
  so the run did not start; the code is used`, then the line `qory keeps the files of the
  run in .qory.` indented by two spaces. A person's branch that is only behind its base
  does not stop here, see [Work on a person's change
  request](#work-on-a-persons-change-request).
- `git cannot check out commit <c> of <ref>, where the run starts, so the run did not
  start; the code is used`, then a line indented by two spaces: `The
  checkout in <path> failed: <git line>`
- `The fetch of the history of repository <path> failed.`, then a line indented by two
  spaces: `git fetch below commit <c> from <system> failed: <git line>; the code is used`

An instance without the feature `workflow_model` returns 404 with no error code to the run
API. The run then works on `target_version` with no branch.

A write run on the branch pushes what the agent left to it: see [The push step of a write
run](run-push.md#the-push-step-of-a-write-run).

Each of these stops the run before the compose, exit 1, and the run's record shows the
run as failed with no session. `<commit>` is the commit's first 12 characters:

- `A read target is on another host, so the run did not start; the code is used`, before
  any fetch, with the read target and the two hosts on line 2
- `A read target is of another owner, so the run did not start; the code is used`, before
  any fetch, on a host with `same_owner_reads`, such as github.com
- `A read target is inside another, so the run did not start; the code is used`, before
  any fetch
- `The working folder has .qory/repositories, so the run did not start; the code is used`,
  and `The working folder's .qory is not a folder, so the run did not start; the code is
  used`, before the fetch of the read targets
- `A target is not a repository path, so the run did not start; the code is used`, and the
  same for a read target, before any fetch, with the path on line 2, or with `<path> is
  not a repository path on <host>.` on line 2 for a path that does not match the host's
  `path_rule`
- `ask Qory Apiary's instance admin to check the adapter of the target: the run's
  documents set the target version <version>, and qory fetches a target at a version
  only when the version is a commit id of 40 or 64 hex digits; the code is used`, before
  any fetch
- `The commit <commit> that the run's documents set is not on <path> on <host>. The fetch
  through the run's gateway failed: <git's line>; the code is used`
- `<host> does not serve the commit <commit> of <path> by its id, or does not have that
  commit. The fetch through the run's gateway failed: <git's line>; the code is used`,
  from a server that git reaches over git's protocol version 0 or 1 and that does not
  allow a fetch of a commit it does not list, which git's
  `uploadpack.allowReachableSHA1InWant` allows. Over protocol version 2, which git uses by
  default, git's server needs no such setting.

Each of these errors stops the run before the code is sent, exit 2:

- `leave out -f: a run from a run code composes the harness in Qory Apiary's response to
  the code, or the checkout's qory.yaml or harness.yaml`
- `leave out the runtime <name>: a run from a run code takes its runtime from Qory
  Apiary's response to the code`
- `leave out --model, --effort, --tier and --tier-effort: a run from a run code takes them
  from Qory Apiary's response to the code`
- `leave out the arguments after --: a run from a run code starts its workflow with the
  arguments qory sets`
- `leave out --timeout: a run from a run code takes its time limit from Qory Apiary`

These stop it after the redemption, exit 1. The code is used, so qory needs a new one:

- `update qory, or ask an instance admin of Qory Apiary:` and the next line `the response
  to the run code does not pass qory's checks: <reason>; the code is used`, where
  `<reason>` is a check that failed, such as `it breaks documents.schema.json`, and
  contains no value of the response but a member's name, an id, a revision or a byte
  count. Documents with a step other than `workflow`, documents of the step
  `workflow` with no `workflow`, and documents whose `must_understand` lists a member that
  the schema does not define, stop with `it breaks documents.schema.json`. Documents that
  pass the schema and break one of its rules that the schema cannot state stop with the
  same lines, then the rule on a third line indented by two spaces: `deliver lists <type>
  twice`, with `<type>` cut to 19 characters, or `read_targets, change_requests or the
  destinations list one entry twice`
- `ask Qory Apiary's instance admin: the run's <member> …; the code is used`, for
  documents whose `build` has a place that `dev.qory.run.built` cannot take: one with
  `qak_`, `qrk_`, `qecr_`, `qecn_`, `qecp_`, `qecg_`, `qeci_`, `qecd_` or `qecm_` in it.
  The schema refuses every other wrong place first, one with upper-case letters among
  them, with `it breaks documents.schema.json`
- `set wall.image, wall.user and wall.prebuild_image in forager.yaml: qory needs them to
  build the target's image; the code is used`, for
  documents with `build`, before any container starts, which closes the run with the
  reason `machine_setup_invalid`
- `set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance
  admin: the run's <member> is not under <registry>; the code is used`, for documents
  whose `build.image_destination` or `build.environment_destination` is not under
  `pool.registry`, before any container starts, which closes the run with the reason
  `machine_setup_invalid`
- `qory and the wall user are not one ordinary user, so the run stopped; the code is used`
  and the next line `qory runs as uid <uid> and the wall user is uid <uid>; qory needs
  one ordinary user for both.`, where a `wall.user` that is not `<uid>` or
  `<uid>:<gid>` prints, cleaned, in place of the second `uid <uid>`: see
  [The wall](run.md#the-wall)
- `The run settings set no runtime, so the run did not start; the code is used.` and the
  next line `qory runs one of claude and codex.`, when the documents
  contain no `run_settings`, a null one, or `run_settings` whose `runtime` is missing,
  empty or null, before anything is installed or fetched. Documents of the step workflow start an
  agent session, so they require `run_settings` with a `runtime`; qory checks for them
  before the schema check. Qory Apiary sends the runtime of the workspace, or of the
  workflow's settings when they set one; qory sets no default runtime
- `qory runs a run code's workflow on one of claude and codex,` and the next line `and
  not on <runtime>; the code is used`, before anything is fetched
- `Qory Apiary lists <host> as a <kind> forge, which this qory does not handle; the code
  is used.` and the next line `Update qory.`, when `run_settings.forges` has a `kind`
  that no entry of [qory's forge list](../contracts/harness/v1/README.md#the-forges)
  has, before anything is fetched
- `add a <kind> workflow-<workflow> to <harness>, or set another workflow in Qory
  Apiary: the composed harness has no skill or command workflow-<workflow> or <workflow>
  (workflow_not_in_harness); the code is used`, after the compose, which closes the run
  with the reason `workflow_not_in_harness`; [What the run takes from the
  response](#what-the-run-takes-from-the-response) lists the values of `<kind>` and
  `<harness>`
- `The workflow <workflow> only reads the checkout and the run has no wall, so the run
  did not start`, after the compose, for a read run with no wall, which closes the run
  with the reason `read_needs_wall`
- `The workflow <workflow> writes to the checkout and the run has no wall, so the run
  did not start`, after the compose, for a run that is not a read run and has no wall,
  which closes the run with the reason `write_needs_wall`; see [Read
  workflows](run-reviews.md#read-workflows)
- `The workflow <workflow> only reads the checkout and wall.setup is inside, so the run
  did not start`, after the compose, for a read run with `wall.setup: inside`, which
  closes the run with the reason `read_needs_setup_outside`; it ends with `so the session
  did not start` before a later session that only reads
- `Allow Docker for the image <image>, or remove docker: true from the workflow
  <workflow> (image_without_docker)`, at the join, for a session whose workflow sets
  `docker: true` on an image with no Docker; a run from a run code ends it with `; the
  code is used`; see [Nested Docker](run.md#nested-docker)
- `The setup container of this run was not removed, so the session did not start`,
  after the setup, for a read run whose setup container was not removed, which closes the
  run with the reason `read_needs_setup_removed`; see [Read workflows](run-reviews.md#read-workflows)
- `add a skill workflow-<workflow> to <harness>, or set another runtime in Qory Apiary:
  codex runs no command by its name from a headless start, and the composed harness has
  no skill workflow-<workflow> or <workflow>; the code is used`, after the compose, for
  a workflow that is only a command on `codex`
- `The run's host proxy, through which qory fetches the run's repositories, did not open:
  <error>; the code is used`, without `; the code is used` for a run given a run key

### The run's harness

The documents contain the harness, a harness document like a checkout's `harness.yaml`,
when the workspace in Qory Apiary sets one. The harness extends a stack, under
`extends`, or defines one: with no `extends`, it lists at least one module and may list
`workflows`, as a `qory-stack.yaml` does. It has no `target`: qory composes a stack it
defines for the run's runtime, `run_settings.runtime`. Its `extends` and the source of
each of its modules are git sources, which `documents.schema.json` requires. A source with no `git` address, a
harness with no `extends` and no module, or `workflows` beside `extends` fails that
schema, and the run stops after the redemption with exit 1 and the line `update qory, or
ask an instance admin of Qory Apiary:`.

When the documents contain a harness, qory writes it to `harness.yaml`, mode 0600, in
the run's folder, and composes that file in place of the checkout's `qory.yaml` or
`harness.yaml`, with `target.runtime` set to the run's runtime for a harness that
defines a stack. qory fetches the stack that the harness extends, and every module that
the harness or the stack's file lists from another repository, through the run's stack
proxy. The stack proxy is a proxy of the run's gateway that passes the hosts of
`gateway.stack_hosts` in the gateway's `forager.yaml` and of the run configuration's
`stack_hosts` alone, with no rule of the run's policy. It sets the run configuration's
harness credentials and no credential of the run's work (see [Hosts of the stack
proxy](run-settings.md#hosts-of-the-stack-proxy)). So list the host of each of those repositories in
one of the two lists, and for a private one, give the run configuration a harness
credential that covers it. qory opens the stack proxy for the compose and
closes it before the session joins.

When the documents contain no harness, qory composes the checkout's `qory.yaml` or
`harness.yaml`, as a run without a run code does, and fetches the stack it extends and
every module from another repository through the run's stack proxy too. The run's host
proxy, with the run's credentials, fetches only the run's repositories. When the checkout
has neither file, the run stops with exit 1, before anything is fetched:

- `The run's documents contain no harness and the checkout has no qory.yaml or
  harness.yaml; the code is used`

These stop a run whose documents contain a harness after the redemption, exit 2, before
the run opens and before anything is fetched. `<source>` is `extends`, `the module
<module>`, or `modules[<n>]` for a module listed without a name:

- `remove the user name and password from the URL of <source> of the harness in the
  workspace's settings in Qory Apiary: the run's stack proxy sets the harness
  credentials of the run configuration, so a source's URL needs none; the code is
  used`, for a URL that has a user part or an `@` between `://` and the first `/`
  after it, whatever comes before the `@`
- `correct the URL of <source> of the harness in the workspace's settings in Qory Apiary:
  qory could not read it as a URL; the code is used`
- `write the host in the URL of <source> of the harness in the workspace's settings in
  Qory Apiary in ASCII, with the xn-- form for an international name: the host has a
  character outside ASCII, which git may map to another, such as a fullwidth @ to @; the
  code is used`, for a host that has a character outside ASCII once its
  percent-encodings are decoded
- `set <source> of the harness in the workspace's settings in Qory Apiary to an https
  source: <url> is not an https URL with a host, and qory fetches a harness only over
  https; the code is used`, with `its URL` in place of `<url>` when `harness_hidden` is
  `true`
- `set the path of <source> of the harness in the workspace's settings in Qory Apiary to
  a folder inside its repository: the path is absolute, the repository's root, or leads
  out of the repository; the code is used`

These stop it during the compose, each with the source as the lines show it. The first
five also stop a run from a run code whose documents contain no harness, and a run given
a run key. Such a run shows `the checkout's harness` or `the run's harness` in place of
`the workspace's harness`, and a module of the checkout's file `in the checkout's
harness` or `in the run's harness`. A run given a run key has no `harness_hidden` and
shows its addresses, so the fifth line applies to it. In place of the sixth, it prints
`The run's stack proxy, through which qory fetches the run's harness, did not open:
<error>`. The first four have `<harness>: ` in front of them in a run whose harness is
hidden:

- `The URL of the base of the checkout's harness has a user name or a password, and it needs
  none: the run's stack proxy sets the harness credentials.`, exit 2, before the base is
  fetched, for a checkout's file whose `extends` has a URL with a user part or an `@`
  between `://` and the first `/` after it; `qory could not read the URL of the base of ….`
  and `The host in the URL of the base of … has a character outside ASCII, which git may map
  to another, such as a fullwidth @ to @.` for the other two checks of a module source below
- `The URL of the module <module> has a user name or a password, and it needs none: the
  run's stack proxy sets the harness credentials.`, with the line `The source of the module
  <module> is in the base of the workspace's harness.` after it, exit 2, before any
  module is fetched, for a module source in the stack's file whose URL has a user part
  or an `@` between `://` and the first `/` after it, and `modules[<n>]` in place of `the
  module <module>` for a module listed without a name
- `qory could not read the URL of the module <module>.`, with the same line after it, exit
  2, before any module is fetched
- `The host in the URL of the module <module> has a character outside ASCII, which git may
  map to another, such as a fullwidth @ to @.`, with the same line after it, exit 2, before
  any module is fetched
- when `harness_hidden` is `false`, `<url> has no branch or tag <ref>`, exit 2, when the
  repository has none, and `The fetch of <url> at <ref> through the run's stack proxy
  failed: <cause>`, exit 1, when the fetch failed, as it does for a commit that the
  repository does not have
- `The run's stack proxy, through which qory fetches <harness>, did not open: <error>; the
  code is used`, exit 1, where `<harness>` is `the workspace's harness` or `the checkout's
  harness`
- `qory run could not write the workspace's harness in the run's folder <folder>: <error>;
  the code is used`, exit 1

The stack file of a git base, the `qory.yaml` of the base's repository, and the
`qory.yaml` of a repository that lists the exports a source selects may be links that
the repository contains. When such a link leads outside the clone, qory stops with
exit 2 before it reads the file, for a run from a run code and for any other run:

- `Make the qory-stack.yaml link in the base stack point inside the repository.`, then
  `The qory-stack.yaml of the base stack links outside its repository.` and `extends is
  <url>#<ref>:<path>.`; a run that Qory Apiary started prints only the last two. When the
  harness is hidden, the line is `<harness>: The qory-stack.yaml in the folder of <base>
  links outside its repository; the code is used`, where `<base>` is `the base of the
  workspace's harness` or `the base of the checkout's harness`
- `Make the qory.yaml link at the root of the base stack's repository point inside it.`,
  then `The qory.yaml at the root of the base stack's repository links outside it.` and the
  same last line; a run that Qory Apiary started prints only the last two. When the harness is
  hidden, the line is `<harness>: The qory.yaml at the root of <base> links outside its
  repository; the code is used`
- `the qory.yaml of the repository of <source> links outside its repository`, and
  `qory.yaml in <url> at <ref> links outside the repository` when the harness is shown

When `harness_hidden` is `true`, every harness source counts as hidden: the documents'
harness, the checkout's file, the stack either one extends, and every module they list.
Each line, each event of the run's record and each error then shows the source by a
phrase and the module by its name, in place of a URL, a ref and a folder:

- `qory run: fetched the base of <harness> at <commit> in <n>s`, where `<harness>` is
  `the workspace's harness` or `the checkout's harness`, and `qory run: fetched the module
  <module> at <commit> in <n>s` for a module from another repository;
- `harness "base of <harness>" at <commit>` and `harness "module <module>" at <commit>` in
  Forager's line `session <n> starts on this machine: …`;
- a file of the stack as its path from the stack's folder, such as `README.md in the base
  of the workspace's harness`, a file of a module as `<path> in the module <module>`, and
  no path in `<run>/sources`;
- none of git's output, which can contain the URL.

When the stack that the harness extends has no `name`, the compose report records the
base as `base`, not by its folder. The clones are in folders of `<run>/sources` named by a
hash of the URL. The addresses are still in files on the machine that qory's user can
read: in each clone's `.git/config` and `FETCH_HEAD`, in the run's `harness.yaml`, and in
the compose report beside the home, `<home>-report.json`. Behind a wall, the agent's
container gets none of them: Forager stops a run with a mount that is, contains or lies
inside qory's state directory, which contains the run's folder, before the agent starts,
and qory stops a run whose mounts would include a harness report before the harness is
fetched, as [What `qory run` does](run.md#what-qory-run-does) describes.

These stop a run whose harness is hidden during the compose, each with the source by its
phrase:

- `The fetch of <source> through the run's stack proxy failed: <cause>; the code is used`,
  exit 1, where `<cause>` is the status the stack proxy or the host returned, such as `the
  stack proxy returned 403, as it does for a host that neither list of stack hosts contains,
  and for a host of the run configuration's stack_hosts that the gateway's policy denies or
  has path rules for`, or git's exit status
- `The run's stack proxy returned 407 Proxy Authentication Required to the password Forager
  set for the run, so the fetch of <source> failed; the code is used`, exit 1
- `The repository of <source> has no branch or tag by the ref it is set to; the code is
  used`, exit 2
- `The URL of <source> is not an https URL; qory fetches git sources only over https; the
  code is used`, exit 2
- `<source> exports <export> at a folder that is not there; the code is used`, exit 2, with
  the first letter in upper case
- `The path of the module <module> is absolute, the repository's root, or leads out of the
  repository; the code is used`, exit 2, for a module of the stack's file or of the
  checkout's file. A module with no name shows as `modules[<i>]`. For the `extends` of the
  checkout's file, the line starts with `The path of the base of <harness>`.
- `<harness>: <cause>; the code is used`, for any other error of exit 2, where `<harness>` is
  the workspace's harness or the checkout's harness. One such `<cause>` is `module <module>:
  qory.yaml in <source>: exports.dir <stacks or modules> is not a directory inside the
  repository`, for an `exports.dir` that is absolute or leads out of its repository.
- `<cause>; the code is used`, for any other error of any other exit status, which stays as
  it is

`<cause>` is the error without its fix line, and without its final full stop. A cause that
already ends with `; the code is used` stays as it is. A collision prints its table, without
the stack lines that resolve it, and no such line.

When `harness_hidden` is `false`, the lines and errors show the addresses, as for any
harness.

### A hidden harness

When the documents set `harness_hidden` to `true`, the home contains copies of every
module's files in place of links, as the home of a walled run does: `modules/<name>`,
each skill, agent, command and hook, and each `files` entry. qory also sets Forager's
`HarnessHidden` for the run.

The copy follows these rules:

- A link inside a module is copied as the file or directory it leads to.
- A link that leads out of the module stops the run, exit 1, before the session starts,
  with one of these errors. In a run that Qory Apiary started, the text has no fix. In a
  run from a run code, `; the code is used` is its end:
  - `Remove the link <path> from module <name> or point it inside the module.`, then `The
    link <path> of module <name> leads to <target>, outside the module, and qory copies
    only the module's files into the home`, for a link to a file or directory outside the
    module;
  - the same line 1, then `The link <path> of module <name> leads out of the module, and
    qory copies only the module's files into the home`, for a link out of the module that
    leads to nothing.
- Without a wall, the copy contains the files that the stack's `only` or `exclude`
  leave out, as a link to the module shows them. Behind a wall, the copy leaves them
  out.
- A folder below the module's top that holds a `qory-module.yaml` or a `.claude-plugin/plugin.json` is another module, and
  the copy leaves the folder out. To compose that module, select it in the stack by its
  name.

Forager reads every regular file of the home as the session starts, before its join
ends. Then, in each `dev.qory.run.log` chunk of the session, the lines of its setup
steps among them, and in each event that the runtime's descriptor maps from an output
or hook record, Forager replaces text with `[harness text: <path>]` when the text
matches either of these:

- at least 3 consecutive lines of one file, each line compared without the whitespace
  at its start and its end, and the lines that are empty without it skipped;
- at least 200 consecutive characters of one file, line breaks included.

`<path>` is the file's path in the home, such as `skills/greet/SKILL.md`. A shorter
match stays as it is. Forager masks none of these:

- the command and arguments in `session.started`;
- the lines of the host steps, such as the fetch and the compose;
- the lines of a setup that runs outside a session;
- the copy of the runtime's output that `qory run` prints to its stdout and stderr;
- the failure line of a join that fails before Forager reads the home, and the error
  of the join.

Forager masks no text of a file that contains a zero byte, and `qory run` prints
`qory run: the text of the harness file <path> is not masked: it contains a zero byte`.

The join fails, before the runtime starts, when the home is over one of Forager's
limits. Each error starts with its fix:

- more than 10,000 regular files: `make the harness home at most 10000 files: <path> is
  file 10001`;
- a file of more than 1 MiB (1,048,576 bytes): `make each harness file at most 1048576
  bytes: <path> has <size>`;
- more than 16 MiB (16,777,216 bytes) in all, not counting the files that contain a
  zero byte: `make the harness files at most 16777216 bytes in all: with <path> they
  have <size>`.

### A run of several sessions

A run whose documents set `shared_run` to `true` runs one session after another on its
checkout and its branch, until Qory Apiary ends it. After each session, once the suite's
result is posted and the push step passed, qory sends the next-session request over the
gateway's link: the session's number, the state the session ended in, and its reason. qory
sends no request after a session that ended `paused`, that a stop ended, that did not join,
or whose push step failed or found the run ended; the run closes as that session ended. When
qory returns the work item for a check or a demo that failed before session 1, it sends the
request for session 1 with no session (see [The steps before the
session](run-checks.md#the-steps-before-the-session)). A new session can follow a Codex session that
ended `paused`, see [A Codex session that stops for its model
key](#a-codex-session-that-stops-for-its-model-key).

An agent hook at a session's end runs as a session too, and takes the next number (see
[Agent hooks](run-checks.md#agent-hooks)). qory sends no next-session request for it. So with one agent
hook after session 1, the hook's session is 2. After it, qory sends the request for session
1, and the next session is session 3, whose `previous_session` is session 1.

qory also sends a request before the first session, with `"session": 0` and `"state":
null`, after the fetch and the compose, and after the merge of the base (see [The merge of
the base](#the-merge-of-the-base)). An answer that ends the run closes it `succeeded` with no
session, and qory prints `qory run: No session to run.`. Otherwise session 1 takes the
answer as a later session does, even when its workflow is the documents' one, and a workflow
whose access is not the documents' one stops the run with `run_documents_invalid`, a read
workflow in a run that writes included. The request
fails as one after a session does, with `the request before the first session` in its lines
in place of `the next-session request after session <n>`.

The next-session answer is the end of the run or the next session: its workflow, its
runtime and model settings, its model key (`model_provider_credential_name`), its time
limit, its `type_settings`, whose `full_suite` sets the full suite, its inputs, its
`base_held` (see [The merge of the base](#the-merge-of-the-base)) and its `session_access`
(see [Read workflows](run-reviews.md#read-workflows)). qory does not read a member of the answer that `next-session-answer.schema.json` does not
define, and matches each member's name by exact case, so `Workflow` is not `workflow`. For
the end, qory prints `qory run: Qory Apiary starts no session after session <n>, so the
run ends` and closes the run as the last session ended. For a session, qory prints
`qory run: session <n> starts the workflow <workflow> on <runtime>`, and then:

1. composes the workspace's harness for the session's runtime and model settings in a
   compose step, from the run's sources at the commits of session 1's compose: qory fetches
   nothing, and opens no stack proxy. With no harness document, it composes the checkout's
   `qory.yaml` or `harness.yaml` from a copy of `target_version`, never from the checkout (see
   [What the run takes from the response](#what-the-run-takes-from-the-response)). qory
   composes the home that the run made for itself for the session's runtime alone. A home
   from `--home` or `harness.home` keeps the tree of every runtime composed in it, so a
   later Codex session there gets no tier models when the home also has another runtime's
   tree (see [Tiers](harness.md#tiers));
2. installs the session's runtime, if no session of the run ran it yet, as session 1's
   install does: at the version that the stack pins (see [A pinned
   version](run-runtimes.md#a-pinned-version)), else the newest, with [npm's
   signature](run-runtimes.md#npms-signature) checked (see [The runtime's program](run-runtimes.md#the-runtimes-program));
3. writes the session's inputs, and, for Codex, gives the session a new Codex home and
   removes the home of the session before, with its files;
4. joins the session with the answer's model key and time limit, counted from the agent's
   start. The route to qory serves the session that runs (see [The route to
   qory](run-checks.md#the-route-to-qory)). Each session's agent gets its number in `QORY_SESSION`,
   starting at 1.

The steps before a later session have the setup's limit of 30 minutes from their start. A
later session's steps past that limit close the run `cancelled` with the reason `timeout`,
exit 124, as session 1's setup does. The report beside the home, `<home>-report.json`,
lists each session's number, runtime and tier map in `sessions`, also in a walled Codex run
from a run code, even with one session.

qory composes, installs and runs git for the next session only with proof that the session's
processes stopped: the run has a wall, and no container of the run is kept. A walled run
proves it before the next-session request, and a write run also removes the setup container
then, so no process of the session pushes after Qory Apiary hears that it ended. Without that
proof the run closes `failed` before the request, a run without a push step too, with a line
that ends `session <n> does not start; the code is used`. A removal that fails closes it
`failed` too, with `Session <n> could not start.`, and on the next line `The removal of
the setup container failed: <cause>.` A read run with no wall has no such proof, so it
ends after session 1 when Qory Apiary starts a session 2. A push between two sessions
needs the same proof, and so does every push of a run with a change request; without it
the push step fails with `qory run: A container of the session may still run and write the
working folder.`, and on the next line `Because of that container, qory pushed nothing;
the code is used`.

qory sends the next-session request again after no response, a refusal of the gateway's, a
status of 500 or above or 429 with no refusal, any refusal of Qory Apiary's with a status of
500 or above, and Qory Apiary's `rate_limited` (429). The first wait is 1 s, and each wait
doubles up to 1 minute, for 10 minutes in all. After a refusal with `Retry-After`, qory waits
that long, and doubles a wait only when a refusal has none. Then:

- Qory Apiary's `run_ended`, or a run that is already closed: qory prints `qory run: Qory
  Apiary ended this run, so qory pushes nothing more and no later session starts.`, or the
  line of the gateway's end (see [The push step of a write
  run](run-push.md#the-push-step-of-a-write-run)), and closes the run as the session ended.
- Every other refusal of Qory Apiary's, a status below 500 other than 429 with no refusal,
  or no answer after 10 minutes: the run closes `failed`, exit 1, with the end code
  `next_session_failed` as the reason. An answer outside `next-session-answer.schema.json`,
  or an answer whose `must_understand` lists a member that qory does not read: the run
  closes `failed`, exit 1, with no end code as the reason, since Qory Apiary answered. So
  does an answer whose `inputs.work_item.id` is not the id of the run's work item, in a run
  whose subject has the kind `work_item`: `qory run: Report this run to your Qory Apiary
  admin: its next step belongs to a different work item.`, then `The answer to the next-session
  request has the work item <id in the answer> in inputs.work_item.id, and the run is for
  the work item <id of the run's work item>; the code is used`, with `no work item` in place
  of `the work item <id in the answer>` for an answer that has none. A
  refusal of Qory Apiary's, and a status below 500 other than 429 with no refusal, print the
  cause alone: `qory run: The next-session request after session <n> failed.`, then `Qory
  Apiary returned <status>: <message or code>` or `The gateway returned <status>: <message
  or name of the status>`. No answer after 10 minutes, and an answer that qory does not
  read, print a line that starts with its fix. An answer with `"branch": "main"` and
  `"must_understand": ["/branch"]` gets `qory run: Update qory.`, then `The answer to the
  next-session request after session <n> does not pass qory's checks.` and `The answer does
  not pass them: its must_understand lists a member of next-session-answer.schema.json that
  qory does not read.`
- A stop while qory waits to send the request again, or during the steps before the next
  session: the run closes `cancelled` with the reason `interrupted`, exit 1, with `✗ the
  run was cancelled: qory run got <signal> before session <n> started`.
- A runtime qory does not run, a workflow whose access differs from the run's level, except a
  reading session (see [A reading session in a run that
  writes](run-reviews.md#a-reading-session-in-a-run-that-writes)) and a review join (see [A review session in
  a run that writes](run-reviews.md#a-review-session-in-a-run-that-writes)), or a step before the
  session that fails, such as the runtime's install: the run closes `failed`, exit 1, with
  the step's line, and the session does not join. For the access, the reason is
  `run_documents_invalid`, and the line `Workflow <workflow> needs <access> access; the run
  has <access>; the code is used`. A Codex home of the session before that
  qory cannot remove ends the run so, with `qory run: qory could not remove the Codex home
  of session <n-1> before session <n>.`, then `The removal of <folder> failed: <error>`.
- A harness that is the checkout's file ends the run so too when the session cannot
  compose it at `target_version`:
  - with no `target_version` that the fetch used: `qory run: The run's documents set no
    commit, so a later session cannot read the harness file.`, then `Session <n> needs the
    commit that session 1 used; the code is used`;
  - when the copy of the target or of a read target failed, at the fetch or before the
    session: `qory run: Later sessions need a copy of <repository> as this run fetched
    it.`, then `qory could not make the copy; the code is used`. A repository path too
    long for its line is shortened there, and the line after it has the full name. The
    step in which the copy failed, the fetch or the compose, has the cause as one more
    line, in a run whose documents set `shared_run` and in a walled Codex run from a run
    code: `qory run: the copy of <repository> for later sessions failed: <cause>`;
  - when an absolute link or path of the commit points into the checkout, which session 1
    read and a later session does not: `qory run: Change an absolute link or path of the
    harness to a relative one inside the repository.`, then `Later sessions read the harness
    from the commit that session 1 used, and the link <path> points outside it, to <place>;
    the code is used`. For an absolute path of a module, the line has `the path of module
    <name>` in place of `the link <path>`, and for the path of a stack that a file extends,
    `the path that <file> extends`;
  - when the compose finds a harness file in a folder above the copy of the commit, outside
    the repository: `qory run: Move the harness section into the repository's qory.yaml.`,
    then `Later sessions read only the files of the commit that session 1 used; the code is
    used`.

  If session 1 found its harness file in a folder above the checkout, a later session does
  not read it: move the harness section into the repository's qory.yaml. The later session
  stops with the line of the last item, or, when no folder above qory's state directory has
  a harness file, with `Add a qory-stack.yaml, or a harness section to qory.yaml or harness.yaml.`

Each push step stores a version of each output that the session before it wrote to the
outbox, and removes that output from the outbox (see [The outputs of a
session](run-push.md#the-outputs-of-a-session)). An output that no session wrote again is not stored
again. The members that `pushed-commits` marks list every commit of the run except the
base's commits that a merge of the base brought in, since the run's start commit is set once,
at session 1. When no session of the run pushed to the target, they list the branch's
commits past the run's target version and past each base version that the run merged, see
[The outputs of a session](run-push.md#the-outputs-of-a-session). The commits that earlier sessions
pushed stay on the branch.

#### A Codex session that stops for its model key

When the gateway stops a session of Codex for its model key, at the key's limit
(`model_key_limit`) or after the model provider rejected the key (`model_key_switch`), a
walled Codex run that gets its run configuration from Qory Apiary goes on in a new session:
a run from a run code, whether its documents set `shared_run` or not, a run given a run key,
a run through `gateway.server.via`, and a run on a machine with an access key. qory prints
`qory run: session <n> stopped: usage limit, so session <m> starts`, or `access refused` in
place of `usage limit`. The gateway picks the new session's key as it joins, a usable key of
the run. When no key is usable, the new session stops at once.

The new session runs the same workflow, with the same inputs and `previous_session`, and
gets a new Codex home, so the conversation starts again: Codex encrypts its reasoning for the
account of one key. The new session keeps the checkout, the commits pushed and what is left
of the paused session's time limit. qory sends no next-session request between the two
sessions.

A run with no run code keeps the harness that session 1 composed, with no new compose, and
the new session works in the folder that session 1 worked in. qory writes the session's
`inputs.json` again and loads the push checks of the harness again. With a submit program,
the new session starts with an empty outbox, so only the fault file of the last session
counts. The git session runs once, after the last session, and the work of every session
comes back to your checkout then: see [A run that may write works in a
copy](run-push.md#a-run-that-may-write-works-in-a-copy). When the run ends before the new session
starts, as when a stop comes between the two sessions, nothing comes back: the copy stays,
and qory prints where it is. A setup container that qory cannot remove before the new session
closes the run `failed`, and qory prints the removal's error.

The run closes `paused` when a session stops on a key that stopped a session of the run
before, or when the run's record has no model key for the session, or when the run's time
limit has passed. A run without a wall, and a run that gets no run configuration from Qory
Apiary, such as one with `--local`, close `paused` after the first such session. A run of
Claude Code starts no new session: the gateway sends a refused request again with another key
within the session.

### The merge of the base

A run whose documents set `shared_run` merges the head of the target's default branch, the
base, into its work branch with `git merge --no-ff`, and never rebases. It does so when the
documents have `access: write` and the target is a repository with a default branch. A
workflow declared `write-no-push`, such as Verify's, does not change that: qory merges the
base before the first session, and only then. Each merge is a
step of kind `merge`, named `merge <base> into <branch>`. Each folder of a change request
merges its own base in a step of its own, named `merge <base> into <branch> in <folder>`
for a folder other than the working folder; a conflict there prints `qory run: Conflicts
with <base> in <folder>: <files>.` (see [Work on a person's change
request](#work-on-a-persons-change-request)):

- before the first session, after the compose;
- after each session that pushes, between the commit and the push. Items 1 to 4 of [The push
  step of a write run](run-push.md#the-push-step-of-a-write-run), the commit and its checks, are then a
  step of kind `commit`, named `commit to <branch>`, and the step of kind `push` pushes the
  session's commits and qory's merge commit. The full suite and the hooks at the session's end
  run between the merge and the push, on that merge commit. When the merge has conflicts, they
  run on the session's commit, and qory pushes it before it leaves the merge in progress for
  the next session;
- after a review join or a reading session in a write run.

In a run that writes, qory never pushes a merge commit by itself. The merge before the first
session, or after a session that pushes nothing, stays in the working folder until the next
push after a session. That push carries it out when the session has a commit, or when the full
suite ran on the merge to its end. With no such push in the run, the merge commit is not pushed.

In a run whose sessions push nothing, such as Verify's, qory runs the project's test command on
the merge commit before the first session, also with `full_suite` false:

- green: qory pushes the merge commit in a step of kind `push`, with no scope check, and the
  sessions start;
- red: qory pushes nothing and starts no session. It prints `qory run: The tests failed after
  main was merged in, so no agent starts.`, with the name of the base's branch, and the work item
  goes back with the verdict `changes-requested` and the point of the full suite. qory sends the
  request before the first session, then the verdict, then the request after session 1;
- when the tests cannot run, qory pushes nothing, and the run fails as with a suite that did
  not run;
- with no test command, qory pushes the merge commit untested.

Each folder runs the test command of its file. While the merge of one folder has conflicts, qory
runs no tests and pushes no merge commit of any folder.

With `base_held` true, qory skips a merge: the value in the documents skips the merge before
the first session, and the value in each next-session answer skips the merge after the
session that the answer starts. The step of kind `commit` still comes before the push.

The next-session request of a run that pushes a repository or merges the base has the facts of
the work branch, each listed in its `must_understand`:

- `draft_version`, in each request after a session: the work branch's head before the merge, or
  its pushed head while a merge commit of qory is not pushed;
- `base` and `base_version`, after a merge step: `current` when the work branch has the
  base's head already, `merged` after a merge with no conflict, or `conflicted` after a merge
  with conflicts, and the base's head that qory merged or tried to merge. While a merge commit
  is not pushed, the request has neither. The first request after the push that carries it out
  has `merged`, also when a newer merge is not pushed yet. When a newer merge has conflicts, that
  request has `conflicted`, and the first one after the conflicts are resolved has `merged` with
  the base that the pushed branch has.

With no merge, because `base_held` is true, the target has no default branch, or the session
is one of a `write-no-push` run, a request after a session has `draft_version` alone, and the
request before the first session has none of the three.

A merge with conflicts ends its step succeeded, and prints `qory run: Conflicts with <base>
in: <files>.`, with at most 10 files, then `and <n> more`. The merge stays in progress in the
working folder for the next session. qory also makes the merge-start commit: the commit that
`git merge-tree --write-tree` makes of the work branch's head and the base's head, with the
conflict markers, and those two heads as its parents. It is at `refs/qory/merge-start` in the
repository's folder, and `inputs.json` has its id in `qory.merge_start`. qory reads the id
that it recorded, never the ref, which the session can change. Each file with a conflict is
as the merge-start commit has it, with its labels on the markers, so a file that the session
leaves as it is changes nothing from that commit; the index keeps git's conflict, as `git
status` shows it. A path that the merge-start commit has as no file or link keeps the file
that `git merge` wrote. The commit step after the next session ends the merge so:

- when the files have none of the merge-start commit's conflicts left, qory commits the merge,
  with the base's head as its second parent. `.qory` comes from the merge-start commit, so a
  change of the base in `.qory` comes with the merge;
- when a file still has one, qory commits the session's work with one parent, adds the commit
  to `qory.unfinished_merge_commits`, and keeps the merge in progress. The next merge step
  makes no new merge, and the request has `base` `conflicted` again;
- when the session committed the merge itself, qory keeps that commit, unless it or the
  session's last commit still has a conflict: then qory moves the branch back to the commit
  before the session's merge, keeps the files, and ends the merge as in the two cases before;
- when `.git/MERGE_HEAD` has a commit other than the base's head, the step fails with
  `repository_check_failed`.

The scope check of a workflow with no `plan` (see [The scope check before the
push](run-push.md#the-scope-check-before-the-push)) skips the base's commits, and measures each other
commit as follows. Here the draft head is the work branch's head before the merge, and a listed
commit is one in `qory.unfinished_merge_commits`.

- From the merge-start commit: a commit whose parents are exactly the draft head and the
  base's head, in that order, as qory and `git merge` make it, and a listed commit whose one
  parent is the draft head.
- From that listed commit: a commit whose parents are exactly a listed commit and the base's
  head, in that order. The listed commit has the base's changes already, so a change that
  takes them back out counts.
- From every parent, the base's head included: any other commit with the base's head as a
  parent. The base's changes then count as the session's and can stop the push.
- From its one parent: a listed commit elsewhere.
- From each parent, as a union: every other commit.

A scope check of a plan type gets the same ids in `inputs.json`: measure commits the same way.

A path that the setup changed, that the commit leaves out, and that the merge changes too is
set aside for the merge, then put back with the base's change merged in. Where the two change
the same lines, or the base removed the file or its folder, the file goes back as the setup left
it: the session runs in what the setup built. A file in a folder that the base made a link keeps
the merge's link. qory's merge commit has git's merged version of a setup file. After a merge
with conflicts, each commit that qory makes, of the merge or of a resolution that still has the
markers, has `merge_start`'s version, outside a path with a conflict. A setup file that the
agent commits itself, also in its own merge, stays as it committed it. A path with a conflict of
the merge stays as the merge left it, for the session to resolve. A setup that runs while the
merge has conflicts is read from `merge_start`, so neither the base's changes nor a path with a
conflict count as the setup's. A link, or a path that the setup removed, stays as the merge left
it too.

A merge fails, with `repository_check_failed`, when the two branches have no commit in
common, when the fetched history does not reach a commit that both have, when they conflict in
`.qory/`, when the working folder has a merge in progress that qory did not start, or when
git's merge differs from the one that qory worked out. Each such line starts with its fix. A merge that
fails ends its step failed, and the run closes `failed` with `repository_check_failed`, or with
`forge_unreachable` when reading the base failed. After a session, the session's commits are
tested and pushed, and its outputs stored, first.

A commit step that fails aborts a merge still in progress, in that step. A run that ends with
a merge in progress aborts it with no step, also after a stop. When that abort fails, qory
prints its line, and a run that succeeded, or failed with no reason, closes `failed` with
`repository_check_failed`, exit 1.

### The verdict of a session that does not judge

A walled run from a run code whose workflow has `judges: false` in the composed stack's
`workflows` table, and every run of several sessions, checks each POST
that a program behind the wall sends to the run API. The check uses the `judges` of the
session that runs when the POST arrives, which is the value of `workflow.judges` in that
session's `inputs.json`: `false` for a workflow with `judges: false`, and `true` for a
workflow with `judges: true`, with no `judges`, or with no entry in the table. A run with
no run code has no such check.
Set `judges` in a workflow of the harness document that Qory Apiary sends, or in the
stack that the document extends.

- A session with `judges: true` records any verdict; a stage gets 422
  `push_check_failed` when the verdict is not `passed`: line 1 is `Record the stage only with
  passed.` and line 2 is `The session sent the verdict <kind>.` A stage that breaks the [verdict
  format](../contracts/harness/v1/README.md#the-verdict-format) gets line 1 `Send the stage
  as {id, reason}, as contracts/harness/v1/verdict.schema.json defines it.` and the
  broken rules on line 2. A `stage` of `null` is no stage. A verdict that
  cannot be read in one way, in the body of `/verdict` or in a file of a push of the type
  `verdict`, gets line 1 `Send the verdict as one JSON object, with each member once in
  lower case.` and the cause on line 2.
- A session with `judges: false` records the verdict `escalate` or no verdict. A POST to
  `/verdict` with `passed` or `changes-requested`, and a push of the type `verdict` with
  one in a file, under any name, get 422 `push_check_failed`: line 1 is `Record escalate
  or no verdict: a later workflow of the stage judges this work.` and line 2 is the cause.
  The run API reads only a push of the exact type `verdict` as a verdict: type names are
  lower case and match exactly, so a file named `verdict.json` in another type is no
  verdict. A verdict `escalate` with a track gets 422 `push_check_failed` too:
  line 1 is `Record the verdict with no track: a later workflow of the stage judges this
  work.` and line 2 is `The session sent a track, and only a session that judges proposes
  one.` A `track` of `null` is no track. A verdict with a `stage` gets 422
  `push_check_failed` too: line 1 is `Record the verdict with no stage: only a session that
  judges picks the start.` and line 2 is `The session sent a stage.`
- A request to the run API that no running session sent, such as one from the setup
  container, from a container that the agent starts or between two sessions, gets 403
  `run_api_no_session` from Forager, and nothing of it is stored. A verdict that a session
  sent and that is checked only after that session ended gets 422 `push_check_failed`,
  `escalate` too: line 1 is `Post the verdict from a session of the run.` and line 2 is
  `The run takes no verdict between its sessions.`
- A POST that cannot be read in one way gets 422 `push_check_failed` too, for every
  session and while no session runs: a verdict with a member
  twice or a member in another case, a push with a member twice, or with a
  member whose name differs only in case (`Send each member of the push once, in lower
  case, and push again.`), a body that is no push (`Send the push as qory artifact push
  sends it, and push again.`), and a path that spells `/verdict` or `/artifacts` with a
  trailing or doubled slash: line 1 is `Send the POST to the run's /verdict or /artifacts
  path.` and line 2 is `The path of the POST is another spelling of it.` Forager cuts
  a query and decodes percent-escapes before it passes the path, so only the slash
  spellings reach the check in a run. The check stops a query and a percent-escape too,
  so a caller that passes the path as it is gets the same 422.
- Every other POST, such as a push of another type, `pushed-commits` and `next-session`,
  passes.

### A push that sets a member that qory fills

A walled run through a gateway that sends the run API address stops each POST of
`/artifacts` from behind the wall, the agent's or a setup command's, that sets a member
that qory fills. The members are those that a type of the run's composed `process.yaml`
marks with `x-qory-fill`, such as `base` of `pull-request` when it is marked
`pushed-base`. The check applies in every such run, with or without push checks, and with
or without a limit on verdicts. It reads the types of the session that runs.

- A push of such a type whose file is a JSON object with a marked member gets 422
  `push_check_failed`. Line 1 is `Remove <member> from the <type> output: qory fills it at
  the push.`, the line that the outbox has for the same member, and the message has no
  other line. With several marked members, `<member>` is the first in alphabetical order.
- A push of a withdrawal with no files, a push of another type, a file that is no JSON
  object, and a POST of another path pass this check.
- In a run whose types mark such a member, a push that cannot be read in one way, a file
  with a marked member twice, and a path that spells `/artifacts` with a trailing or
  doubled slash get the 422 and the lines of [The verdict of a session that does not
  judge](#the-verdict-of-a-session-that-does-not-judge).

qory sets these members when it stores the outbox of a session, from the host. That store
does not pass this check, so the version of the outbox has the members filled from the
push.

## Work on a person's change request

The run documents may list `change_requests`: the change requests that the run writes to,
such as pull requests that people opened. Each has a `collection`, a `ref`, a `write_path`,
which is its branch, a `why`, `source`, `named` or `grouped`, and may have a `base_ref`, the
branch it merges into. A `grouped` one with no `ref` has no change request yet.

Each change request gets a folder, a checkout of its repository on its branch:

- The change request with `why` `source` in the target's collection is the working folder:
  the run's branch is its `write_path`, in place of `<write_place.ref>`.
- Every other one gets `.qory/change-requests/<name>`, which git status of the working
  folder leaves out. `<name>` is the collection and the ref, or the `write_path` for a change
  request with no `ref`, in lower-case letters, digits
  and `-`, cut to 40 characters, then `-` and the first 8 hexadecimal digits of their
  SHA-256. It is the same in every run, whatever the order of the list, so a later run works
  in the same folder.
- Change requests with the same collection and `write_path` share one folder: the working
  folder when it is one of them, else the one whose name sorts first.
- A change request is in the repository of the target or of a read target, by its
  collection. In a read target's repository, the run writes only to the change request's
  branch: that read target has no read-only checkout beside the folder, and the run
  delivers nothing there.

Each folder starts at the head of its branch at the forge, never at a version or a pushed
commit. The switch prints `qory run: on branch <branch> at <commit> in <folder>` for each
folder other than the working folder. These stop the run before the first session:

- `Take change request <ref> out of the run: Qory can't write to it.`, for a change request
  with no `write_path`, such as a pull request from a fork, for one whose collection is
  neither the target's nor a read target's with an address, and for documents whose target
  has no address. qory reads the rest of the documents, so the run opens and closes `failed`
  with the reason `run_documents_invalid`, and Qory Apiary shows the line.
- `qory run: Ask the instance admin of Qory Apiary to fix change request <ref>: write_path
  <name> is no branch name.`, and the same for `base_ref`: a name that starts with `-`,
  `HEAD`, or one that `git check-ref-format refs/heads/<name>` refuses. git sees no other
  command with it before this check.
- `qory run: Push branch <branch> of <path> again, or take change request <ref> out of the
  run: the branch is gone.`: qory never creates a person's branch.
- `qory run: qory could not read branch <branch> of <path>: <error>`
- `qory run: Remove .qory/change-requests from the repository: qory clones change requests
  there.`

qory keeps the files of the run in `.qory`, and composed the harness from the `.qory` of the
target version. The `.qory` of the working folder's branch must be the same:

- A branch that changed `.qory` since it was cut from its base stops the run before the
  checkout: `qory run: Branch <branch> changed .qory after commit <c>; the code is used`,
  then `qory keeps the files of the run in .qory.` indented by two spaces.
- A branch that did not, and is only behind its base, is checked out. The merge of the base
  before the first session brings the newer `.qory`, and qory then compares it with the
  target version's. When they still differ, the run stops before the first session: `qory run: After the merge of <base>, branch <branch> has
  another .qory than commit <c>; the code is used`, then `qory keeps the files of the run
  in .qory.` indented by two spaces. `<c>` is the target version.
- A run that merges no base before its first session stops such a branch at the checkout,
  with `Commit <c> of <ref> has a .qory folder that differs from the one at target version
  <c>, so the run did not start; the code is used`: a run that does not set `shared_run`, one
  whose documents set `base_held`, one whose documents do not have `access: write`, a working
  folder with no base, and a branch whose base qory did not find.

`inputs.json` has `qory.change_requests`, one entry per change request, in the documents'
order: `{"name", "folder", "collection", "ref", "why", "write_path", "base_ref"}`. `folder`
is `.` or `.qory/change-requests/<name>`, relative to the working folder. `name` is the
folder's name, which a file reference takes as its container, `<name>: <path>`; the entries
of one folder have the same name. `base_ref` is absent for a change request with none. Each
hidden character in their text is written as `<U+XXXX>`. Each entry also has, for its folder,
what the top-level members say of the working folder: `merge_start`,
`unfinished_merge_commits` and `branch_base`, where the folder's branch meets its base. Each is
absent when empty. Each entry also has `harness_extensions`: the `harness.extensions` of the
folder's `qory.yaml` or `harness.yaml` at the commit that the folder is at before session 1,
qory's merge of the base included, `{}` when that commit has
neither, and for `.` the top-level `harness_extensions`. Each entry also has `commands`, the
`commands` section of the same file, read the same way, and for `.` the top-level `commands`. A folder's value is its file alone,
without the keys of a stack that the file extends; `.` has the composed keys. qory reads each
folder's file with git once, before session 1, so a later session gets the same value, and a
change in the folder does not count. qory checks the file as it checks the working folder's
`qory.yaml`, and does not compose its harness. A file that does not pass stops the run before
session 1 with `harness_invalid`, and so do a commit with both names and a file that is a
link or more than 1 MiB.
The refusal names the file, and the change request or the folder. The top-level `base_held` holds the merge of every folder. A scope check of a folder other than `.` reads that folder's `merge_start`,
`unfinished_merge_commits` and `branch_base` as the top-level members, and gets `--folder
<name>`. The next-session request
has `change_requests`, one entry per folder other than the working folder, by its `name`:
its `draft_version` after a session, and the `base` and `base_version` of its merge, left out
when qory made no merge in the folder, as when `base_held` holds every merge. qory lists
`/change_requests` in `must_understand` whenever it sends it.

Each folder merges its `base_ref`, or the default branch of its repository when it has none
(see [The merge of the base](#the-merge-of-the-base)). A folder whose change requests have
different bases, a change request with no `base_ref` counting as one with the default
branch, merges no base, and the fetch prints `qory run: no base merged into
<branch>: its change requests have different bases.`

A folder whose change requests all have `why` `grouped` and whose `write_path` starts with
`qory/` is on a branch that qory alone writes; any other folder is on a person's branch. Such
a branch may not be the default branch or a `base_ref`. It starts at the newest commit that
`pushed_commits` lists for its place, else at its head at the forge, else at the head of its
base or the default branch, and the push creates it. A branch that moved while the run worked stops the push with
`push_head_changed`, with no merge.

The push step checks each folder that has new commits with the scope rule of the session's
plan (see [The scope check before the push](run-push.md#the-scope-check-before-the-push)) and pushes
it to its branch alone, as a fast-forward with no lease. When a person pushed to the branch
while the session worked, qory merges the branch's new head into the folder, as it merges a
base. In a session that runs the full suite or a hook, it does so before them, and prints `qory run: merged the new commits on <branch>.` In any other
session, and for commits that arrive while the suite or a hook runs, it does so at the push and
pushes once more, plainly, with no test of the merge. It then prints `qory run: merged the new
commits on <branch> and pushed again.` The commits that the run records leave out the person's. When qory cannot do
that, it pushes the run's commits to a branch of its own instead: `write_place.ref` for
the working folder, `<write_place.ref>-<name>` for any other folder. A folder with a shallow
history fetches all of it first, so the forge takes that branch also when the person's
commits are on no branch there anymore. The run closes `failed` with the reason
`push_head_changed`, and the step ends with one of these lines, then `  The run's commits
are on <branch>.`:

- `qory run: Merge <branch> by hand: its new commits conflict with this run's.`: the merge
  has conflicts, and qory aborts it.
- `qory run: Merge <branch> by hand: it moved again during the push.`
- `qory run: Merge <branch> by hand: it has new commits.`, then `  The run's commits before the
  refused one are on <branch>.`: the check for keys refused a commit, so qory merges nothing.
  This line is in the step's log, and the run ends `push_key_found`.
- `qory run: Branch <branch> changed .qory after commit <c>; the code is used`, then `qory
  keeps the files of the run in .qory.` indented by two spaces: the new commits on the
  working folder's branch change `.qory`, and qory does not merge them.
- `qory run: Push branch <branch> again, then merge this run's commits into it: the branch is
  gone.`

The other folders push all the same.

Before every git in the folder of a change request other than the working folder, qory checks
the way to it: a link at `.qory`, `.qory/change-requests` or `.qory/change-requests/<name>`
would take git outside the working folder. The step then stops with the cause `it has the
link <path>, and git would read and write through that link`, and qory pushes nothing from
any folder:

- The push step: `qory run: The check of repository <path> failed, so qory committed and
  pushed nothing: <cause>; the code is used`. The run closes `failed` with no reason.
- The merge of a base: its line for a check that failed, and the run closes `failed` with the
  reason `repository_check_failed`.
- A review: `qory run: The check of repository <path> failed, so the review did not
  start`, then `It has the link <path>, and git would read and write through that link;
  the code is used` indented by two spaces. The review checks the way again before it
  fetches a folder's base and before it copies a folder's commit.

The version that the step stores covers the working folder. The record of pushed commits
lists each place that the step pushed. A later run of a person's branch starts at its head
at the forge, and a later run on `write_place.ref` at that branch's own push. When the working folder is a change request's branch,
an output that marks `pushed-branch` gets no version, and the step prints `qory run: stored
no <type> output: the run pushed to a change request's branch.`

In a step manifest, the folder of a change request other than the working folder is the
repository whose value is the folder's `name`, as a further repository is the one with its
path. A step of the folder runs in `.qory/change-requests/<name>` of the step's clone, from
the folder's git source, and the entries of `put_back` with that `name` are the folder's: its
base commit, check folders and keep places. A value that is both a folder's `name` and the
path of a repository of the run stops the run before the setup, see [The steps before the
session](run-checks.md#the-steps-before-the-session).
