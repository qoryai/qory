# Changelog

Every release of qory, newest first, in the shape of [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
The version numbers follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html); before 1.0 a minor
release may change what an existing document does, and states it under Upgrading.

## [Unreleased]

### Upgrading

- Remove `name` and `description` from the `qory-module.yaml` of a module that also has a
  `.claude-plugin/plugin.json`. That file defines both.
- Where `wall.helper` is set, point it at the Linux build of this release. A walled run
  that has variables to unset, as every run of Claude Code has, starts its launch through
  a step of that build; an earlier release's build does not have the step, so with one
  such a run fails as it starts.
- qory needs git 2.38 or later.
- Compose again each home outside the checkout that has a module in the checkout. Until
  then, `--check` exits 6 with a `kind` row for each of the module's entries.
- Compose each checkout again to write `exclude_lines` into its report. A report from an
  earlier release has no `exclude_lines`.
- Add `download.docker.com`, `github.com` and `release-assets.githubusercontent.com` to the
  egress of a prebuild's run. Its target step now downloads Docker and the Compose plugin
  from them.
- With nested Docker, the agent's docker commands may bind only paths in the working
  folder. Remove `--privileged`, `--cap-add`, `--device`, `--network host` (and the other
  host namespaces), and every `--security-opt` but `no-new-privileges`: the filter refuses
  them.
- Set `docker: true` on each workflow whose sessions run Docker. A session gets a Docker
  daemon only then, also on an image with `docker: true`; a run with no workflow gets
  none.

### Added

- A process of a `process.yaml` may set `start: {application: true, input: <type>}`: an
  application that a member allowed may start it, and gives an artifact of that type with the
  start. The type is an entry of `artifact_types`. See [The process
  document](contracts/harness/v1/README.md#the-process-document).
- A `process.yaml` may set `target: {kind: repository, required: true}`: what the runs of the
  workspace change outside it. `required` is `false` when left out. `type` must be a workspace
  type key, such as `qory.software`. See [A factory's
  process.yaml](contracts/harness/v1/README.md#a-factorys-processyaml).
- You can work on a work item of Qory Apiary in Claude Code or Codex on your computer. Log in
  with `qory apiary login <address>`, then type `work on 341`. qory prepares each workflow,
  runs the project's tests and hooks with your rights, pushes the work, and stores its
  outputs. You approve on the work item's page. See `docs/work-item.md`.
- `events.jsonl` of a Codex run has what the agent did. Behind a wall, it has the prompt, each
  tool call and each subagent. With `codex exec --json`, it has the main agent's texts, also
  without a wall. See Codex behind a wall in `docs/run-runtimes.md`.
- The page of a walled Codex run shows a call that failed as **Failed**, and one that `qory`
  refused in a limited session as **Not run: denied**. `events.jsonl` has the error or the
  reason. See Codex behind a wall in `docs/run-runtimes.md`.
- The page of a walled Codex run shows every text of a subagent. Before, it showed only the
  last one.
- Codex can run a review session and the session that writes the locked checks. qory checks
  each command, read and write of such a session before it runs, as it does on Claude Code,
  and gives the session the file tools of `qory_review`. A short test run before each such
  session checks that the installed Codex keeps these limits, and the session does not start
  if it does not. These sessions need Codex 0.180.0 or later. See A limited session on Codex in
  `docs/run-runtimes.md`.
- `qory run` reads `unfinished_held` of the run documents. With `true`, a session that does
  not succeed, or a run that ends with a fault, pushes neither what the agent left nor the
  commits since the last push.
- `contracts/harness/v1/verification.schema.json`: a matrix row may have `stand_ins`, the
  outside systems that a stand-in replaced in every check that shows the criterion.
- A Claude Code plugin is a module: a module's source may lead to a folder with
  `.claude-plugin/plugin.json`. The compose reads the plugin's skills, agents, commands,
  output styles, servers and hooks, and lets a run use the skills, commands and agents. See
  Add a Claude Code plugin in `docs/harness.md`.
- `contracts/harness/v1/verification.schema.json`: a file in `proof` may have `at`, where
  the film shows the result, in seconds from the start of the film.
- An image with `docker: true` can have `runtime: runc` where qory and its Docker engine
  themselves run in a pod with `hostUsers: false`. On any other machine, a run on such an
  image is refused before any container starts. Use it for your own work only: whoever
  writes the image can take the run's key. See Nested Docker in `docs/run.md`.
- A release tag publishes `qory`'s six images for `linux/amd64` and `linux/arm64`, as
  `ghcr.io/qoryai/qory`, `qory-gateway`, `qory-agent`, `qory-agent-docker`,
  `qory-prebuild` and `qory-machine`. Each has the version, the minor version and `latest`
  as tags, such as `0.14.0`, `0.14` and `latest`; a version such as `0.14.0-rc.1` is the
  only tag.
- `images/machine`, the image of a machine that runs one run from a run code, on any host
  that starts containers. It has `qory`, Docker and the `agent-docker` and `prebuild`
  images, trusts the gateway's certificate that it is given, and ends with the exit status
  of `qory run`. See The machine image in `docs/run.md`.
- The machine image gives the agent the CPU limit of the machine's container, unless
  `wall.cpus` is set. It also keeps one eighth of the container's memory, and at least
  512 MiB, for `qory` and Docker, so commands that use too much memory do not end `qory
  run`. See The machine's CPUs and memory in `docs/run.md`.
- In a walled run with a CPU limit, Node and Python count that many CPUs, not the
  machine's. When a walled run reaches its memory limit, the kernel ends a command before
  the agent in most cases.
- `wall.ca_trust` in `forager.yaml` adds a file or a variable that a program of the image
  reads its trusted authorities from, such as
  `ca_trust: [{encoding: pem, path: /opt/tool/certs.pem}]`. A walled run adds its
  certificate there, beside the places it always does.
- `contracts/harness/v1/verification.schema.json`: a matrix row may have the state
  `person`, for a criterion only a person can judge, and `proof`, the files that show the
  result, each a `type` and a `file`. A row has `proof`, `evidence`, or both. The document
  may have `sensitive_areas`, each an `area` and the changed `files` in it, and `look_at`,
  at most 5 sentences on what a person looks at before they accept the work. A criterion
  that could not be checked is `not_met`. The review after Verify raises no finding for a
  `person` row, and closes the open finding of its criterion.
- A `qory-stack.yaml` may list `allowed_skills`, the harness skills a run may load on every
  runtime: skill names, or `["*"]` for all. Without it, the `Skill(harness:<name>)` rules
  of the Claude Code settings decide, as before.
- A session's `inputs.json` has `qory.install`, the checkout's `commands.install`, which the
  harness runs in the agent's container once per session, before its first check. It is
  `""` when the checkout sets none.
- A session's `inputs.json` has `qory.runtime`, the session's runtime; `qory.model`, the
  model of the session, absent when the harness sets none; `qory.agent_models`, the model
  of each agent whose tier's model the runtime writes into it; and `qory.parsers_path`,
  the folder of the parser packages in the agent image.
- A session's `inputs.json` has `qory.runtime_limits.shell_call_max_ms` and
  `qory.runtime_limits.background_calls`, the `limits` of the session's runtime in its
  Forager descriptor, beside `inactivity_ms`. Claude Code has 3600000 and `true`, Codex
  `background_calls` `true` alone.
- The launch of a runtime whose Forager descriptor has a shell-call cap sets the cap's
  variable: Claude Code's `BASH_MAX_TIMEOUT_MS` is 3600000, in place of a value in the
  configuration's `env`. A module that sets the variable fails the compose.
- The agent image has the Node package `yaml` 2.9.1 in `/opt/qory/parsers`.
- The agent image has `web-tree-sitter` 0.27.3 in `/opt/qory/parsers` and the grammars of
  Go, Rust, Java, C#, Ruby, PHP, Kotlin and Swift in `/opt/qory/parsers/grammars`, which a
  session's `inputs.json` has as `qory.code_grammars`.
- `contracts/harness/v1/forges.json` lists the forges qory knows, github.com, gitlab.com
  and codeberg.org, each with its kind, name, command line program, repository path rules
  and release download address. See The forges in `contracts/harness/v1/README.md`.
- `qory run` checks the paths of a run's repositories, and `qory destination clone` the
  path of a destination, by the rules of their host's entry in `forges.json`:
  `path_rule`, `case_fold` and `same_owner_reads`. `qory run` takes the entry of a host
  that `forges.json` does not list from `run_settings.forges` of the run documents, and
  stops a run whose `run_settings.forges` has a kind of forge that it does not handle.
  github.com keeps its rules. A gitlab.com path has a group and a name at least, and a
  codeberg.org path is owner/name. A path that does not match its host's `path_rule`
  stops with `<path> is not a repository path on <host>.`, on github.com too, where the
  line said owner/name.
- A module's `qory-module.yaml` may list `generated_folders`: names of folders that a build
  writes, such as `bin` and `obj`. qory treats them as it treats `node_modules`: a plain
  folder's copy back counts nothing there toward its limit of 100000 files, and in a
  repository a change there that the setup's ignore rules cover keeps no copy. Today's nine
  names moved to `contracts/harness/v1/generated-folders.json`.
- Prebuild also builds on Alpine bases.
- The diagnostics document from `qory apiary run diagnose` may contain `outputs`, each
  output the run stored with its delivery, and `run.target.change_kinds`, the target's
  kinds of change request. See `docs/apiary.md`. The Qory Apiary skill's steps to find
  why a run failed include both.
- `qory apiary run diagnose` prints every event of a long run. When the first answer of Qory
  Apiary leaves earlier events out, qory requests them page by page and prints one document.
  It can have more than 5,000 events and 8 MiB, the limits of one answer. With a Qory
  Apiary that does not have `events_before` yet, the document is as before. See
  `docs/apiary.md`.
- A module's `qory-module.yaml` may list `fetch`: shell lines that fetch a tool's binaries
  for the version the project installed, such as `pnpm exec playwright install chromium`.
  `inputs.json` lists them in `qory.fetch`, and the harness runs them at the start of the
  session. qory runs them in the full suite between `commands.install` and
  `commands.test`; a failed one fails the suite.
- List, set and unset the variables and secrets of an organisation, a workspace or a
  target on Qory Apiary with `qory apiary variable list`, `set <NAME>` and `unset <NAME>`,
  each with one of `--org <org>`, `--workspace <org>/<workspace>` and `--target
  <org>/<workspace>/<target>`, by the target's `tg_` id. `list` prints each name with its
  scope, its value or `secret`, `locked`, and `set here` or `inherited`, and `--json` the
  list as Qory Apiary sent it. `set` reads the value from standard input, never from an
  argument, and `--secret` sets a secret. See Variables and secrets in `docs/apiary.md`.
- `qory apiary variable set` and `unset` sign with the member key that `qory apiary login
  <address>` makes, so Qory Apiary shows you as the person who changed the value. The key is
  in `~/.config/qory/apiary/<host>/member`, beside the diagnostics key.
- `qory setup skill` writes the Qory Apiary skill, `qory-apiary/SKILL.md`, into each
  runtime's skill folder in your home folder. With it, an agent reads runs on Qory Apiary
  and sets the variables that a run waits for. For a secret, it gives you the command, and
  you type the value at qory's prompt.
- Each session's `inputs.json` lists the names of the run's session secrets in
  `qory.credential_variables`, so the harness treats those variables as credentials. The
  secrets also reach the app and the steps that name them; an agent hook's session gets
  none. When a session secret takes the place of an `--env` value, `qory run` says
  `<host> sets it`.
- A `run_again` point of a verdict may have `variables`, the names of 1 to 32 run variables
  that a check needed and the run did not have, so Qory Apiary can ask a person to set
  them. `qory run verdict --points` takes it; an `answer` or `go_back` point has none.
- A step manifest takes `start`: the app that the steps reach, with its `command`, `port`,
  `minutes` and an optional image resolver, `resolve`. qory checks it with the rest of the
  manifest; `minutes` may not exceed the run's time limit.
- The harness contract describes the image resolver of `start.resolve`: it writes
  `images.json`, at most 20 image names, and `skipped.json`, at most 20 names it could not
  resolve, to `$QORY_RESOLVE_OUTPUT`, and each failure has a line that starts with its fix.
- A run whose step manifest has `start` starts the app before the steps of each pass, from
  a copy of what the pass runs on, with the run's variables and secrets and the images of
  `images.json`. Each step's command of the pass gets `QORY_APP_ADDRESS`,
  `http://localhost:<port>/`, which qory forwards to the app. That port is taken in the
  step's container: a check that starts a server on it fails, and Playwright's `webServer`
  needs `reuseExistingServer: true`. The setup container goes before the first step. Each
  pass has `start.json` and `start.log` in the step results. When the app does not start, no
  step of the pass runs, and each step gets the start's line. When its container may still
  run, the run stops with Forager's line. When the app ends during a pass, the failed step
  and the steps left of the pass get its end as their line, such as `Fix the app: it exited
  with 3 during the checks.`, and `start.json` has it in `ended`.
- Each step's command gets a writable folder at `/run/qory/output` (`QORY_STEP_OUTPUT`),
  which qory copies to `output/` in the step's results, at most 64 MiB a step and 256 MiB a
  run. A step manifest takes `inputs`, 1 to 10 artifact types, whose files each step's
  command reads at `/run/qory/inputs/<type>/` (`QORY_STEP_INPUTS`), in the versions that
  the session reads. Each step, install and image resolver container gets 1 GiB of
  `/dev/shm` when the session's limits set no size.
- A step of the step manifest takes `harness: true`: its command gets the composed harness
  home, read-only, at `/opt/qory/harness`, and its installs do not.
- A step of the step manifest takes `variables: true`: its command gets each variable of
  the setup container that the top-level `variables` array of a JSON file of its inputs
  lists, at most 32 names in all, and its installs do not. Each value is masked in the
  step's log.
- An entry of wall.images_allow can give a runtime and nested Docker: {prefix:
  registry.example/org/, runtime: sysbox-runc, docker: true}. An image by reference under
  it starts under that runtime, with nested Docker when docker is true. A plain prefix
  works as before.
- The target step of a prebuild adds Docker 29.10.2 and the Compose plugin 5.8.1 to the
  image, with `iptables`, so a session under the nested Docker daemon can run `docker
  compose up`. It downloads them from `download.docker.com`, `github.com` and
  `release-assets.githubusercontent.com`.
- The `agent-docker` image has the Docker Compose plugin 5.8.1, so `docker compose up`
  works in a session under the nested Docker daemon. The Dockerfile checks the plugin's
  sha256 sum for each architecture and installs it at
  `/usr/local/lib/docker/cli-plugins/docker-compose`.
- A workflow of a stack takes `docker: true`: each session of it that writes gets a Docker
  daemon, on an image that allows Docker. Left out, it is false. The compose refuses
  `docker: true` on a workflow whose access is `read`, since a read session never gets a
  daemon. On an image without Docker, such a session stops before the agent starts with
  `Allow Docker for the image <image>, or remove docker: true from the workflow
  <workflow> (image_without_docker)`, which a run from a run code ends with `; the code
  is used`.
- An enrich hook writes notes in Markdown for the sessions after it: a program hook to the
  path in `QORY_HOOK_NOTES`, an agent hook to `qory.hook_session.notes` of its
  `inputs.json`. qory copies each non-empty notes file beside every later `inputs.json` of
  the run, as `hook-notes/<session>-<index>.md`, and lists it in `qory.hook_notes`. A link,
  or a file over 1 MiB, is not copied; `notes_skipped` in the hook's record gives the
  reason.
- A session's `inputs.json` has `qory.session_env`, the path of Forager's file of the
  session's environment as the session sees it.
- A settings fragment can start node as `$QORY_NODE`, in a hook's `command` or in an element
  of its `args`: the compose writes node's absolute path there, the image's for a walled run
  and the one on the `PATH` otherwise. The prebuild links `/usr/local/bin/node` to an
  image's node that is elsewhere, such as `/usr/bin/node`.
- A run that closes `outputs_invalid` names the type of the output that failed as
  `outputs` in its `dev.qory.run.exited`.
- A grouped change request on a `qory/` branch is on a branch that qory alone writes: a run
  creates it from its base, and a push to it that finds another head stops with no merge.
- A session's `inputs.json` has `qory.process`, `qory.trigger` and `qory.started_by`, and
  its start line shows them.
- Before the push of a write run, qory checks the session's commits for keys: each added or
  changed path, added line, message and header, for the key shapes of Forager's masker, a PEM
  private key and the run's secrets. A key or a file over 16 MiB stops the push of its commit
  and of those after it, more than 500 commits stop all, and the run ends `push_key_found`; the
  line has the kind of key, the file, the line and the commit, never the key. The value of a
  variable counts as a secret when the variable's name has a word such as `KEY`, `TOKEN`,
  `SECRET` or `PASSWORD`; a password under another name does not stop the push. A secret saved with
  a line break at its end is also masked and found without it, when 8 characters or more are
  left. See [The check for keys before the push](docs/run-push.md#the-check-for-keys-before-the-push).
- `process.yaml` takes a `qory.process/v2` document: every process of a workspace, each
  with a `pr_` id, its stages, what starts it (take in, an event, new feedback or a member),
  `start_stage`, `then`, `round_limit`, `access` and `machine`, and the document's
  `chain_limit`. Several processes may start on one event kind. A `qory.process/v1`
  document reads as one process that starts at take in. See [The process
  document](contracts/harness/v1/README.md#the-process-document).
- The full suite's command comes from the repository: the top-level `commands` of its
  `qory.yaml` or `harness.yaml`, `install`, `lint`, `types`, `build` and `test`, each one
  shell line, run as written. The suite runs `<install> && <test>`, or `<test>` alone, and
  passes when it exits 0; qory reads no result file of it. A repository that sets no `test`
  runs no suite. The build plan's `Commands` table no longer sets it. `inputs.json` has the
  keys that are set as `qory.commands`, and each change request folder's as its entry's
  `commands`. Every push check gets `inputs.json` after `--inputs`. See [The full
  suite](docs/run-checks.md#the-full-suite).
- A run with change requests in other folders runs the full suite of each folder whose
  `qory.yaml` sets `commands.test`, also when the working folder's sets none, and the review
  reads it; the image of the after step needs `setsid` for them. See [The full
  suite](docs/run-checks.md#the-full-suite). A locked check whose `repository` is a folder's
  `name` runs in that folder.
- Verify runs no steps before its session for a work item with no acceptance criteria,
  such as one on the fast track or a person's change request, and for one whose criteria
  no test checks: each criterion that is not removed has the `check` `Person` or
  `Demo: <title>`. With no criteria, the verification needs no criterion and no
  `criteria_version`; otherwise it lists each criterion of the approved version. See [A
  work item that needs no locked check](docs/run-checks.md#a-work-item-that-needs-no-locked-check).
  The `check` of a criterion in the [acceptance criteria
  format](contracts/harness/v1/README.md#the-acceptance-criteria-format) is exactly
  `Tests`, `Person` or `Demo: <title>`, and other text fails the schema.
- A point of a `changes-requested` verdict may have the action `go_back`, a new action of the
  [verdict format](contracts/harness/v1/README.md#the-verdict-format): the work goes back
  to the start of its stage where the process allows it; elsewhere the point counts as
  `run_again`. A `go_back` point has `text`, may have `fix`, and has no `question`. `qory run
  verdict changes-requested --points <file>` takes it. With `escalate` it exits 2 with `Set
  the action of each point of --points to answer or run_again: escalate takes no other.` An
  `escalate` that qory posts over the agent's `changes-requested` has each `go_back` point
  as `run_again`.
- A run works on the change requests that its documents list in `change_requests`, such as
  pull requests that people opened. The change request of the work item's source is the
  working folder, on its branch; every other one gets the folder
  `.qory/change-requests/<name>`, and `inputs.json` lists each in `qory.change_requests`.
  Each folder starts at its branch's head at the forge, merges its `base_ref` or the default
  branch, passes the scope rule, and is pushed to its branch alone, never created or
  replaced. When a person pushed to the branch meanwhile, qory merges the new commits and
  pushes again; on a conflict, it keeps the run's commits on `qory/<work item id>`, or
  `qory/<work item id>-<name>` for a folder other than the working folder. A change request
  that qory cannot write to, such as one from a fork, closes the run with
  `run_documents_invalid` before its session. Each entry of `qory.change_requests` has its
  folder's `merge_start`, `unfinished_merge_commits` and `branch_base`, which
  the scope check of that folder reads, and the next-session request has `change_requests`,
  each folder's `draft_version`, `base` and `base_version` by its name. A review session
  reads each folder in `qory.review_session.repositories`. A person's branch that is only
  behind a change of `.qory` on its base runs once the merge of the base brought that
  change; a branch that changed `.qory` stops the run, and so do commits that a person
  pushes during the run and that change `.qory`. A link on the way to a change
  request's folder stops every git there. See [Work on a
  person's change request](docs/run-code.md#work-on-a-persons-change-request).
- `qory run verdict passed --stage <id> --stage-reason <text>` picks the stage where a work
  item in no stage starts: the member `stage` of the verdict format, `{id, reason}`, only
  with `passed`. A mistake exits 2 before anything is sent. A verdict that qory posts in
  the agent's place has no stage. See [The verdict format](contracts/harness/v1/README.md#the-verdict-format).
- `inputs.json` has `qory.agent_variables`: the variables, sorted, that any runtime of this
  release sets to mark a process as run by an agent, such as `CLAUDECODE`. A harness can
  remove them from a command that must run as it does outside an agent.
- A decided question's `decision` may have `changed`: the kind of change the agent made to
  something a person approved or answered, as the module names it, such as `criterion` or
  `already_met`. See [the questions format](contracts/harness/v1/README.md#the-questions-format).
- In a run whose documents set `shared_run`, one session can only read while the others
  write. A session at `read` whose workflow has no `review_group` sees the checkout read-only,
  and qory commits and pushes nothing for it. The next session can write and push again. A
  session is at `read` when its workflow declares it, or when the documents or the
  next-session answer set `session_access: read` for it. See [A
  reading session in a run that writes](docs/run-reviews.md#a-reading-session-in-a-run-that-writes).
- A session at `read` or `write-no-push` cannot push an artifact type that `deliver` of the run
  documents lists. See [Read workflows](docs/run-reviews.md#read-workflows).
- A run whose documents set `shared_run` and that pushes a work branch merges the target's
  default branch into it before the first session and after each session, in a step of
  kind `merge`, unless `base_held` is true. A conflict prints `qory run: Conflicts with <base> in:
  <files>.` and stays open for the next session; a run that ends with it open aborts it.
  After a session, the commit and its checks are a step of kind `commit` before the merge.
  See [The merge of the base](docs/run-code.md#the-merge-of-the-base).
- A run whose documents set `shared_run` sends the next-session request before the first
  session too, with session `0`. Session 1 runs as its answer sets, and an answer that ends
  the run closes it with no session: `qory run: No session to run.`
- The next-session request has `draft_version`, `base` and `base_version`.
- `inputs.json` has `qory.merge_start` and `qory.unfinished_merge_commits` after a merge of
  the base with conflicts.
- `process.yaml` takes a stage `id` and a process `work_stage`. qory refuses an id or a
  `work_stage` that is not a stage id, two stages with the same id, and a `work_stage`
  that no stage has.
- A stage in `process.yaml` can have `hands_over`, `true` or `false`, and `false` when
  left out. qory refuses any other value.
- An artifact type in `process.yaml` can say who it is for with `audience`: `people`,
  the default, or `agents`. qory passes the key on unchanged.
- A harness can end a run on a fault of its setup by leaving `fault.json` in the outbox;
  qory then stores no output and ends the run `failed` with `harness_invalid`, with the
  harness's reason in the run's log. See [A fault file of the
  harness](docs/run-push.md#a-fault-file-of-the-harness).
- `fault.json` requires `module`, the name of the module whose code wrote the file, and
  the fault's line in the run's log shows that module before the reason. A session's
  `inputs.json` has `qory.workflow.module`, the module of the workflow's skill or command,
  for the session's agent to write there. A run that ends on the file has `fault` in its
  `dev.qory.run.exited`: the module, and whether it comes from the Qory harness or the
  workspace.
- A push check gets the work item's `stage` in `stage.json`, beside `notes.json`, byte
  for byte as the run API returned it. qory writes no `stage.json` when the response has
  no `stage`, or a `stage` that is `null`. See [Commands of a work
  item](docs/run-work-item.md#commands-of-a-work-item).
- A run from a run code whose documents have `build` builds the image of its target
  inside the run, once, before session 1, and then works in that image. `build` has the
  places of the run's images at a registry and the `environment_ref`. qory stops a run
  whose `build` has a place it cannot write to Qory Apiary, before anything is fetched. A
  run whose `build` this machine cannot run closes as failed with the reason
  `machine_setup_invalid` before any container starts: `forager.yaml` must set
  `wall.image`, `wall.user` and `wall.prebuild_image`, and the places must be under
  `pool.registry` when it is set; the line is `set wall.image, wall.user and
  wall.prebuild_image in forager.yaml: qory needs them to build the target's image; the
  code is used`. A run with no wall stops with `set wall.adapter to docker in
  forager.yaml, with no --wall none: a run that builds its target's image runs behind a
  wall; the code is used`, and one whose `wall.images_allow` does not cover
  `image_destination` with `add <image_destination> to wall.images_allow in
  forager.yaml: a run that builds its target's image starts in the image it pushes
  there; the code is used`.
  - The run opens in the image of `wall.images` that the new setting
    `wall.prebuild_image` names, one with `docker: true` and a runtime such as
    `sysbox-runc`; `images/prebuild` defines Qory's, `agent-docker` with the
    `devcontainer` command 0.89.0 and Docker's `buildx` plugin. `wall.image` stays the
    run's default image, in which the push checks run. A run whose policy selects another
    image closes `failed` with `machine_setup_invalid`, and a run whose policy is not the
    one of the run configuration Qory Apiary serves for the workspace closes `failed` with
    `machine_setup_invalid` too, both before anything is fetched.
  - The run's fetch step also fetches the head of the target's default branch into a
    separate folder in qory's state directory, after the line `fetching <repository> at
    its default branch's head to build the environment image`. After the compose,
    Forager's build join runs `qory run prebuild-step` behind the wall, with none of the
    run's variables. It builds on the wall's nested Docker in two steps: the environment
    image from the development container configuration, tagged
    `<environment_destination>:<run id>` when the build keeps it apart, then the target
    image from it, with the tools
    and the wall user added, tagged `<image_destination>:<run id>`. It pushes the
    environment image, when the build keeps one apart and the documents set no
    `environment_image`, then the target image, through the run's proxy with no login,
    and writes the result to `out/result.json`. The build pulls the base image by
    digest first, with `build: pulled the base image <name>@sha256:<digest> in <n>s`.
    This machine's Docker engine builds and keeps none of the images, and its registry
    logins are not read.
  - The build uses the run's proxy without its user name and password: the
    `devcontainer` command, the build's steps, the configuration's commands and the push
    reach the outside through the proxy, and the password reaches none of them, no image
    and no file that qory writes for the build. The build's steps get the proxy as
    Docker's predefined build arguments, and the configuration's commands from a folder
    bound read-only at `/qory/proxy`, so `ssh`, `git://`, UDP and a base image from a host
    outside the run's egress fail. A proxy value that has an `@` but is not such a URL is
    left out, with the line `build: <name> has an @ but is not a URL such as
    http://user:password@host:port; the build runs without it`. A `NO_PROXY` with an `@`
    is left out with the line `build: NO_PROXY has an @, which a list of host names does
    not have; the build runs without it`. The output of `qory run prebuild-step` and its
    `out/result.json` show the proxy's password as `***`. An environment image or
    standard image that the build starts from must not set access to the host in its
    `devcontainer.metadata` label, nor the variables that change what the agent does.
  - qory reads the result and writes the run's `dev.qory.run.built` with the target image
    by digest; with the environment image by digest when one was pushed or the build
    started from `environment_image`; and with the base image by digest when the build
    resolved the image its target step starts from. Then it switches the run to the
    target image by digest. While the gateway does not answer, or answers that it may
    take the switch later, such as with 503, qory sends the same image again, waiting
    longer each time, for up to 2 minutes. A switch still refused closes the run
    `failed` with `build_platform_failed` and `The run built its image, and could not start
    in that image; the code is used`; a switch to an image outside `wall.images_allow`
    closes it with `machine_setup_invalid`. The image's fetch, the hooks, the setup and the
    sessions follow in it.
  - The fetch for the build may take 15 minutes and the build 30 minutes, and neither
    counts in the 30 minutes of the steps before the agent's start; the build's session,
    with the push, may take 40 minutes. Past its limit, the run closes `cancelled` with
    `timeout` and exits 124, and the line names the limit it ran past, for the session
    `the build and its push may take at most 40 minutes`. A build join the
    gateway returned an error for closes the run `failed` with `build_platform_failed`
    and `build: The gateway returned an error for the start of the build: <error>`; one that
    got no response, with `build: The start of the build got no response from the gateway, so
    qory cannot tell whether the build ran`; one whose gateway did not prove the key the run
    key names, with `build: ask Qory Apiary's instance admin to check the run's gateway:
    <cause>, so qory cannot tell whether the build ran`. A switch that failed and may have left
    a container of the run running ends with `The run built its image, and could not start in
    that image. A container of the run may still run; the code is used`. A run Qory Apiary
    closes during the build, or ends before the build join or the switch, ends as one it closes
    during a session does, with Qory Apiary's reason. A build that fails closes the run
    `failed` with `environment_image_missing` when the documents' `environment_image` is not in
    its registry, `prebuilt_image_too_large` when the repository's image is over the limit, and
    otherwise with the reason of its side: `build_config_missing`, `build_config_refused`,
    `build_commands_failed` or `build_platform_failed`. When the `devcontainer` command fails,
    the error ends with the command's error, such as `devcontainer read-configuration exited
    with status 1: Command failed: id -u -n`, also when the command logged it below the info
    level; node's warnings are never that line. When the build wrote no error to its result,
    the next line, `the build's last line: <line>`, quotes the last line it wrote. qory does
    not read a result that is not a regular file. The build's lines show as the build wrote
    them, with no `qory run: ` before them, and never reach the descriptor of `QORY_STATUS_FD`.
    In the step's log, docker's lines do not end with a carriage return or a blank line, and a
    failed docker command adds no line `Exit code <n>`.
- An entry of `exports.modules` may be a map, `{name: nextjs, path:
  software-factory/plugins/nextjs}`, so a repository can keep a module in a folder
  inside another module. The module is read from the folder at `path` under the modules
  directory, and a consumer selects the module by name, `module: nextjs`. A stack of
  that repository that lists `nextjs` without a source reads the same folder. `qory
  config` prints the entry as `{name: nextjs, path:
  software-factory/plugins/nextjs}`. See "Publish stacks and modules" in
  docs/harness.md.
- A session that writes locked checks, of a workflow that another workflow's
  `before_session.pushed_by` names, runs only on Claude Code. On another runtime the run
  stops before the session with `qory run: Use Claude Code for this workflow.` On Claude
  Code the session runs in `dontAsk` mode. It may run only the forms of the checks script,
  qory, git and find that its skills write, each allowed by a rule: `git stash` and `git
  reset` only as `step begin` prints them. Its file tools write no `.git` folder. See "The
  session that writes the locked checks" in docs/run-checks.md.
- The push check of a lock type gets a read-only clone of the session's commit, with each
  further repository at its start commit, as `--clone /qory-push-check/clone`. In its copy
  of `inputs.json`, the checkout's entry of `qory.start_commits` has that path.
- A later session of a run whose documents set `shared_run` and contain no harness
  document composes the checkout's `qory.yaml` or `harness.yaml` and its path modules at
  `target_version`, the commit that session 1 composed, in place of stopping. It does not
  check the hooks' programs again: session 1 checked them in the commit that every
  session's hooks read them from. qory copies the commit into the run directory in the fetch
  step, before any process of the run starts, and checks it out there before session 2. A
  change that a session made on the branch, to these files or to `.git`, reaches no later
  session. The run still stops before the session when the fetch used no `target_version`,
  when the copy failed, when an absolute link or path of the commit points into the
  checkout, and when the harness file is in a folder above the repository.
- Such a later session also finds a path module in a read target's folder under
  `.qory/repositories`, at the commit that the fetch cloned. qory copies each read target
  in the fetch step as it copies `target_version`, so a change that a session made in that
  folder reaches no later session. Each copy adds time to the fetch step, inside session
  1's setup limit, and space in the run directory. A failed copy of the target or of a
  read target stops the session with a line that names the repository.
- A workflow that declares `before_session` runs the steps of a step manifest in step
  containers before its session, and the session reads their results, read-only, from
  `qory.step_results`. The manifest is the one in the newest version that its `pushed_by`
  workflow pushed for the approved version of `pinned_by`. The steps and the session share
  the run's time limit.
- qory removes the setup container before such a session starts, and empties the
  session's artifact folder.
- The installs of a step before a session and the step's command share one home folder,
  `/home/qory-step`, which is `HOME` in each of them. The folder is empty when the step
  starts and removed when it ends, and it has what an install writes to its home folder.
  See "The steps before the session" in docs/run-checks.md.
- New contract: `step-manifest.schema.json`.
- A step manifest may have `install`: at most one command for each repository, such as a
  project's dependency install from its lockfile. Before each step's command, qory runs
  each install in the folder of its repository in the step's clone. Each install runs in a
  separate step container, with the step's `read_only` places, the run's allow list and
  the install's `minutes`. An install's `minutes` do not shorten the step's. An install
  gets no credential, except a package source marked `steps: read`. When an install fails,
  the later installs and the step's command do not run. Each step's `result.json` has
  `install`, the record of each install that ran. `install.log` beside `result.json` has
  the output of the installs, at most 1 MiB. See "The install commands of the step
  manifest" in contracts/harness/v1/README.md.
- `qory.start_commits` in `inputs.json` has an entry for each read target too, at the commit
  the run fetched, with `"read_only": true`.
- `session.run.inactivity` in `forager.yaml`, such as `90m`, stops an agent's session that
  shows no progress for that long: no transcript of the session grows, the runtime and the
  setup commands write nothing, and no hook's event reaches the run. It applies to every
  session on the machine, a run from a run code included, and has no default. The run
  closes `failed`, with no reason, or the next-session request says `failed`, and `qory
  run` prints `Find what the agent waited for in output.log of the run's record, or raise
  session.run.inactivity in forager.yaml.`, then the limit. A
  run of one session exits with the runtime's exit status, or 1 for a signal or an exit 0.
  `inputs.json` has the limit as `qory.runtime_limits.inactivity_ms`, and a later session
  has `qory.previous_session`, how the session before it ended, with `limit` set to
  `inactivity` or `run` when a limit stopped it. A step's `result.json` has `limit`:
  `minutes` when the step ran past its minutes, otherwise `null`.
- `steps: read` on a credential in `forager.yaml` lets a check download from a private
  package source: the gateway adds the key to a check's `GET` and `HEAD` requests to the
  credential's hosts and paths, and the check never gets the key. The credential needs
  `paths`, and a model key takes no `steps`. Use a token that can only read packages. A
  registry's token request gets the credential only for pulls, such as
  `repository:app:pull`; any other scope gets none.
- A scope check gets a read-only copy of the session's `inputs.json`, as `--inputs <path>`
  before `--base`. In the copy, `qory.start_artifacts` is `/qory-push-check/files` and the
  entry of `qory.start_commits` for the checked repository has the path
  `/qory-push-check/artifacts`, so the harness's scope verb finds its snapshot and its checkout.
- `qory.run_id` in `inputs.json` is the id of the run, the same as the session's
  `QORY_RUN_ID`. Behind a wall the agent cannot change the file, so the harness reads the
  run's id there, not from the variable, which the agent can set.
- A walled Codex run has the file `qory-harness-home` in its Codex home, beside `skills/`:
  one line with the path of the harness home, the value of `QORY_HARNESS_HOME`. The skills
  there are a copy outside the harness home, so the harness reads the path of its home in
  this file. qory binds the file read-only, so the agent cannot change it or put another
  file at its path, and the run stops before Codex starts when qory cannot write it.
  See [Codex behind a wall](docs/run-runtimes.md#codex-behind-a-wall).
- Compose refuses a module that ships, for any runtime, a path the harness reads when it
  looks for its home. A module that ships a file or folder named `qory-harness-home` at
  any depth under `files/<runtime>/` gets ``Remove `files/<runtime>/<path>` from module
  <name>.``, with the path up to that name, and the next line ``The harness takes the
  path of its home from a file of that name, so a module cannot ship one.`` A module that
  ships `files/<runtime>/modules`, or `modules/core/qory-module.yaml` at any depth under
  `files/<runtime>/`, gets ``Remove `files/<runtime>/<path>` from module <name>.``, with
  the path up to `modules`, and the next line ``The harness takes a folder that has
  `modules/core/qory-module.yaml` as its home.``
- Compose compares each segment of a reserved path under `files/<runtime>/` without
  regard to case, as a disk that ignores case finds the file:
  `files/claude/Settings.local.json` is refused as `files/claude/settings.local.json` is.
  The refusal shows the path as the module spells it.
- Compose refuses a module that ships `files/copilot/mcp.json`, with ``Remove
  `files/copilot/mcp.json` from module <name>.`` and the next line ``qory starts Copilot
  with a file of that name that has the MCP servers of the modules; ship a server as
  `mcp/<name>.json`.`` Before, Copilot started with that file as its MCP servers, or the
  build stopped with `file exists`. Compose refuses a module that ships anything under
  `files/copilot/workspace`, with ``Remove `files/copilot/workspace` from module
  <name>.`` and the next line ``qory puts the skills and agents of the modules there for
  Copilot; ship a skill as `skills/<name>` and an agent as `agents/<name>.md`.``
- The build stops with ``Remove `files/<runtime>/<path>` from module <name>.`` and the
  next line ``qory writes a file at that path for this runtime, such as a settings
  fragment of a module.``, exit status 2, when a module ships a file at or below a path
  that qory writes from a settings fragment, such as `files/claude/extra.json` or
  `files/claude/extra.json/x.md` beside a fragment `settings/claude/extra.json`. The path
  ends at the file qory wrote. Before, the build stopped with exit status 1 and a `file
  exists` or `not a directory` error that had the path of the staging folder.
- `qory.branch_base` in `inputs.json` is the commit where the work branch was cut and its
  tree id. qory computes it at the start of the run, and after a merge of the base with no
  conflict, or one that finds the base's head in the history already, it is the base's
  head. After a failed read of the commit, or a read of the history that takes longer than 60 seconds, `branch_base` is
  absent, qory prints a line with the cause, and the run goes on.
- Before a review after Verify, qory writes `second/put-back.json` into the step results
  when the step manifest has a `put_back`: for each repository of `put_back.base`, its
  base, its commit, its check folders, the folders above them, and each changed file in
  them with `status`, `where`, `binary` and `put_back`, and with `unread` and
  `tree_config` when they hold. The review session also gets a read-only copy of each
  further repository of `put_back.base`, at `review_copy`. On Claude Code its settings
  allow it to read the step results and these copies.
  When qory cannot write the file, the review does not start: `Start the stage again from
  the work item in Qory Apiary.` with `qory could not list the changed check files for
  the reviewers, so the review did not start: <cause>`. See [The list of changed check
  files](docs/run-reviews.md#the-list-of-changed-check-files).
- Verify's reviewers run in a review session after the Verify session, as the reviewers
  of a write run do. In a run at `write-no-push`, a later session whose workflow declares
  `access: read` and a `review_group` joins read-only, in an empty working folder, with a
  copy of the commit that the checkout is at and a new reports folder, which the Verify
  session's agent cannot write. `qory.review_session` has `commit`, `commit_folder`,
  `diff`, `reports`, `previous_findings` and the new member `verification`, the newest
  verification that the stage wrote, and no `suite_result` or `build_report`. The join
  also reads `qory.step_results`, the results of the steps that qory ran before the Verify
  session. The run stops before the review, `failed`, when the checkout's `HEAD` is
  another commit than the branch's (`The checkout's HEAD is not the commit the review
  reads, so the review did not start`), when the git folder keeps its refs outside the
  files that the copy container reads, when session 1 of the run ran no steps (`Declare
  before_session on the workflow of session 1 in the harness, then start the stage
  again.`), when it reads no
  findings of the work item (`The run reads no findings of the work item, so the review
  did not start`), or when neither Qory Apiary nor a pull-request version of the stage's
  input has a base (`The run has no base commit for the diff, so the review did not
  start`). A pull-request version's base counts only when it is a start of the run that
  wrote the version: that run's target version, `writer.target_version` in the run API,
  or the start that a write run takes from the versions before it; any other base stops
  the run with `The base of the pull request is not the start of its run, so the review
  did not start`. See [A review after Verify](docs/run-reviews.md#a-review-after-verify).
- After the review after Verify, qory posts the round and sends the verdict: `passed`
  when no blocking finding of the stage is open, `changes-requested` otherwise. The round
  has one blocking finding for each cause in Verify's result: `Verify stored no
  verification for this commit.`, or `The stage has no verification of this commit that
  qory can read.` with the cause, `<ID> is not met.` or `<ID> was not verified.`
  (`<ID>` is the criterion's id in upper case, such as `AC-1`), `Demo "<title>" failed.`,
  and one for each locked check of the first pass that did not succeed, such as `A check of
  <ID> failed with exit status <n>.` or `A check of <ID> was stopped by signal <name>.`. A
  verification whose `matrix` is empty counts as one that qory cannot read. A
  finding of a criterion closes only when `matrix` has the criterion as `met` or `person`;
  the others close as fixed in a later round that no longer has their cause. A review
  session that recorded a verdict and left no report gets no round and none of these
  findings.
- A finding of a criterion that is not met has [its
  cause](docs/run-reviews.md#the-cause-of-a-criterion-that-is-not-met) in its proof.
- In a run with steps before the session, qory judges each acceptance criterion from the
  results of both passes, on the commit and in the put-back copy, and keeps the judgement
  where no session can write. A step is of the criterion that its id names, such as
  `ac-3-1`. A push of a `verification` that has as `met` a criterion with a step that did
  not succeed is refused: `Change the state of <id> in the verification from met to
  not_met, and push again.`, with the step's cause on the next line. The review after
  Verify raises `<ID> is not met.` for such a criterion, also when the stage's
  verification is an earlier run's. A criterion with no step, such as one that a demo
  checks, is not checked. See [The steps before the
  session](docs/run-checks.md#the-steps-before-the-session).
- `contracts/harness/v1/verification.schema.json` requires `failed_scenarios`: each demo
  scenario that failed, with the cause, and an empty array when none failed.
- A later session whose workflow declares `before_session` starts when the run has the
  results of the steps before session 1, the workflow's `before_session` is that of
  session 1's workflow, and each repository is at the commit that the steps ran on. It
  reads the same `qory.step_results` as session 1. Before, such a session stopped the run
  with `Put the workflow first in its stage's sequence, outside any loop.` The steps still
  run before session 1 only. A run with no such results stops with `Declare this
  workflow's before_session on the workflow of session 1 too.`, one whose `before_session`
  differs with `Declare the same before_session on this workflow as on the workflow of
  session 1.`, and one at another commit with `Start the stage again from the work item in
  Qory Apiary.` See [A later session of a workflow with
  steps](docs/run-checks.md#a-later-session-of-a-workflow-with-steps).
- qory writes no `open-findings.json` and no `previous_findings` over 64 MiB. The run
  stops before the session with `Close findings of the work item in Qory Apiary, then
  start the stage again` on line 1 and the file with its size on line 2.
- A session whose workflow has `judges: false` proposes no track: a verdict `escalate`
  with a `track`, in a POST of `/verdict` or in a push of the type `verdict`, gets 422
  `push_check_failed` with `Record the verdict with no track: a later workflow of the stage
  judges this work.` on line 1 and `The session sent a track, and only a session that
  judges proposes one.` on line 2. A `track` of `null` is no track.
- In a run at `write-no-push`, a workflow that declares `access: write-no-push` and a
  `review_group` stops the run before its session starts, `failed` with
  `harness_invalid`: ``Remove review_group from this workflow, and start its reviewers
  from a later workflow with `access: read`.`` on line 1 and `The workflow <name> starts
  reviewers in a write-no-push session, so the session did not start` on line 2. Give Verify's
  workflow `judges: false` and no `review_group`, and start the reviewers from a workflow
  with `access: read` and the `review_group`.
- `qory run verdict changes-requested` takes `--points <file>`, a file in the form of
  escalate's: a JSON array of 1 to 20 points, each with the action `run_again` or `go_back`.
  A point with another action exits 2 with `Set the action of each point of --points to
  run_again or go_back: changes-requested takes no other.` on line 1. `passed` with `--points` exits 2 with
  `Leave out --points with passed: a passed verdict has no points.`; the text was `only
  escalate has points`.
- `contracts/harness/v1/path-cases.json`: 50 cases of a `paths` glob against a changed
  file, that every matcher of `paths` must pass.
- `mask.shapes` in `forager.yaml` adds key shapes to the default ones of Forager's mask
  package, such as a vendor's key that starts with `ck_`: qory prints `***` in place of
  each key of such a shape. `qory run`, `qory run resend`, `qory run register`, `qory
  run end`, `qory gateway` and `qory run pool` mask them from the moment
  they have read `forager.yaml`; a line printed before is masked with the default shapes
  only. Every other command that reads `forager.yaml`, such as `qory config`, masks them
  in its last error line. Each entry has the eight members of Forager's `key-shapes.schema.json`. Every
  command that reads `forager.yaml` stops at an unknown or missing member, at a name of a
  default shape or a name twice, and at more shapes than 64 with the default ones; the
  error names the entry, such as `mask.shapes[1].prefix`, and prints no name, prefix or
  alphabet from the file. `qory run` keeps the shapes of its first read of `forager.yaml`
  until it ends. `qory config` lists the names of the added shapes.
- A session's `inputs.json` has `qory.key_shapes`, `key-shapes.json`, when `mask.shapes`
  adds a shape: qory writes the added shapes to `key-shapes.json`, mode 0444, beside
  `inputs.json` in the composed home, so the harness's checks match keys of those shapes
  too. A `key-shapes.json` already in a home from `--home` or `harness.home` stops the run
  before the session, as an `inputs.json` there does. `qory harness remove --runtime`
  removes the file with `inputs.json`.
- `credential_variables` in `forager.yaml` lists the variables of a session that hold a
  credential: each entry a variable's name, or a prefix that ends in `*`, such as
  `CLOUD_*`. Every command that reads `forager.yaml` stops at an entry of another form,
  printed with `***` in place of a key, and at an entry that a key shape matches. A
  session's `inputs.json` has `qory.credential_variables`, always: the entries and the
  variables that the descriptor of the session's runtime lists for its credentials, each
  once, sorted, and `[]` for none. `qory config` lists the entries.
- `wall.step_file_env` in `forager.yaml` lists the variables of a CI job, such as
  `CI_STEP_ENV_FILE`, that point at its step files. `qory run` stops a walled run before
  the agent starts when a mount is or contains the file such a variable points at: the
  mount contains one of Forager's files (`mount_contains_forager_files`). It does the
  same for `GITHUB_ENV`, `GITHUB_PATH`, `GITHUB_OUTPUT`, `GITHUB_STATE` and
  `GITHUB_STEP_SUMMARY`. The list adds to those five and never removes one. Every command
  that reads `forager.yaml` stops at an entry that is not a variable's name.
- `qory run` from a run code runs the workflow hooks of each session, as `hooks.json` lists
  them: the hooks at the session's end after the agent exited, when the session succeeded or
  its work is pushed, and before the push step; the hooks at the start of session 1 before the
  setup commands. qory runs start hooks once, before session 1, so a hook at the start of a
  later session of a shared run that did not run at session 1 is red and does not run. Each
  program hook runs from the file that `target_version` has, the commit that the
  run's fetch checked out, in every session, so a program that a session or an earlier stage changed on the work
  item's branch does not run. It runs in a container of the
  run's image with no network, a read-only `.git` and `.qory`, with the read targets under
  `.qory`, for at most its timeout; qory restores the checkout after each hook. No hook
  runs, and each is red, in a checkout with a repository that is no submodule entry and
  that git does not ignore. A hook that leaves one ends the run with no push. So does a
  hook that changes a submodule entry's folder, or leaves a pipe, a socket or a device in a
  folder that git does not ignore. So does one that changes a `.gitattributes` in an
  ignored folder with tracked files. A red required hook turns the verdict into
  `changes-requested`, and an `escalate` stays `escalate`. An agent hook, and so every
  review hook, runs as a session of the run before the push step. That session takes the
  next session number and reads the checkout read-only with the session's model key. It
  writes its report in the review form to the file at `qory.hook_session.report` of its
  `inputs.json`, and the run API refuses every POST of it. The hook is red when its report
  has a blocking finding, is missing or is not in the review form, or when its session
  failed. Claude Code and Codex run agent hooks; on another runtime an agent hook is red.
  Every hook of a run with no wall is red. A stop while a hook runs posts no verdict. Each
  hook has a record in the run's folder, `hooks/session-<n>.json`. The log keeps the first
  64 KiB of a line of a hook's output, masked, and ends a longer line with `[qory cut the
  rest of this line]`; a secret that crosses the cut leaves none of its bytes in the log,
  unless the secret's text has a run of `*`.
- Session 1 of a run from a run code runs the start hooks of every workflow of the run's
  stage, which qory finds by the documents' `process.stage` in the composed `process.yaml`,
  `qory.process/v1` or `v2`. A later session of one of those workflows takes their records as
  its own, and its `inputs.json` lists them in `qory.start_hooks`, `[{workflow, point, hook,
  state, file}]`, with each record's file in `start-hooks/` beside it. The start hook of a
  later session whose workflow is not in the stage stays red, with the line `The start hooks
  of <workflow> do not run: it is not in this stage.`
- A workflow entry of a stack takes `review_group`, the name of a group role:
  `workflows: {review-implementation: {review_group: reviewers}}`. A review session of the
  workflow expects a report from the members of the group `agents/<review_group>`. A
  value that is no string or no group role name stops the compose with exit 2, and so
  does a group that no module declares or that has no member.
  The agent files of the members lose Bash and Agent on Claude Code: qory writes their
  frontmatter itself, with `tools` without any Bash entry and `disallowedTools` with
  `Bash` and `Agent` first. The build stops, with `Fix the frontmatter of the reviewer
  agent <path>, then run again` on line 1, for a file whose line 1 is not exactly `---`
  and a line break, so also for a file with no frontmatter, a byte order mark or CRLF
  line ends; a frontmatter with a byte that is not printable ASCII or a line break, such
  as a tab or `é`; a `---` between its fences, a `...` line, a merge key `<<` or a flow
  mapping; a `*` anywhere in `tools` or `disallowedTools`; an entry of those keys that is
  not a word of letters, digits and `_` that starts with a letter, or such a word with one
  `(...)` that has no comma, space or parenthesis in it, so `Bash(git log *)` stops; a
  value that is not a string, a bool, an int or a list of them; a string with a character
  outside printable ASCII other than `\n`, `\t` and `\r`, such as `"\u00e9"`; an int or
  bool written in another form than `true`, `false` or the decimal number, such as `007`,
  `0x1F` or `True`, and a plain `yes`, `no`, `on`, `off`, `y` or `n`; or a `tools` key that
  lists only Bash. The step that writes the agent files of Claude Code stops with `Compose
  the reviewer agent <path> for a runtime that can deny it commands, then run again` on
  line 1 when it writes a member for a runtime that cannot deny the agent its commands.
  The frontmatter of a member takes only the keys `name`, `description`, `model`,
  `effort`, `maxTurns`, `color`, `tools` and `disallowedTools`; each value stays as the
  file has it. The source file may also set `paths`, which qory reads and does not pass
  on to the file it writes. Any other key, such as `permissionMode`, `hooks`,
  `mcpServers` or `skills`, stops the build with `Remove the key <key> from the reviewer
  agent <path>, then run again` on line 1 and the keys on line 2.
  In a stack with a `review_group`, the `permissionMode` of every agent on Claude Code must
  be missing, `default`, `dontAsk` or `plan`, because a review session can start any agent.
  Any other value, a null or a value that is no string included, stops the build with `Set
  permissionMode to default, dontAsk or plan in the agent <path>, or remove it, then run
  again`. So does a line with the key `permissionMode` at any indent with another value,
  with `Set line <n> to permissionMode: default, dontAsk or plan in the agent <path>, then
  run again`. In the frontmatter of any agent of such a stack, a character other than a
  printable one, a tab, a line feed or a carriage return before a line feed, such as
  U+2028, U+0085, a byte order mark or U+200B, stops the build with `Remove the character
  U+<hex> from line <n> of the agent <path>, then run again`, and so does a byte that is
  not UTF-8. One byte order mark before the `---` of line 1 stays allowed.
  In the same stack, the frontmatter of every skill and command on Claude Code, notes
  included, sets only `name`, `description`, `argument-hint`, `paths`, `notes_for` and
  `allowed-tools`, and `allowed-tools` lists only `Read`, `Grep` and `Glob`: Claude Code
  adds those tools to the allow rules of the session once the skill runs. Any other key,
  such as `context`, `agent` or `hooks`, stops the build with `Remove the key <key> from
  the skill <path>, then run again`, another tool with `Set allowed-tools to Read, Grep or
  Glob in the skill <path>, or remove it, then run again`, and a line with
  `allowed-tools`, `context`, `agent` or `hooks` at any indent with `Remove the key <key>
  from line <n> of the skill <path>, then run again`. The text of `allowed-tools` has only
  those tools, commas and spaces, or lines of `- <tool>`; a `#`, a quote, a bracket or any
  other character stops the build with `Write allowed-tools on line <n> of the skill
  <path> as Read, Grep or Glob, then run again`, and a `---` in the frontmatter with
  `Remove the --- from the frontmatter of the skill <path>, then run again`. An explicit
  key with `? ` stops the build with `Remove the ? from line <n> of the skill <path>, then
  run again`, a frontmatter in `{ }` or `[ ]` with `Write the frontmatter of the skill
  <path> with one key on each line, not in { } or [ ], then run again`, a line that
  starts with `...`, which ends the YAML document, with `Remove the ... from line <n> of
  the skill <path>, then run again`, a character other than a printable one, a tab, a
  line feed or a carriage return before a line feed, as for an agent, with `Remove the
  character U+<hex> from line <n> of the skill <path>, then run again`, and an
  `allowed-tools` that qory reads from no plain line with `Write allowed-tools: once,
  plain, at the start of a line in the skill <path>, then run again`. `name` and
  `description` are strings, and `argument-hint`, `paths` and `notes_for` strings or lists
  of strings, so `argument-hint: [message]` builds; a value of another type, such as a
  map, stops the build with `Set <key> to a string in the skill <path>, then run again`.
  A command gets `command` in place of `skill`.
- A workflow entry of a stack takes `judges`, a boolean: `workflows: {implement-plan:
  {judges: false}}`. `false` means that a later workflow of the stage judges the work of
  the workflow's session; a value other than `true` or `false`, a quoted `"no"` included,
  stops the compose with exit 2.
- A walled run from a run code checks the verdicts that a program behind the wall posts,
  when a workflow of the run has `judges: false` and in every run of several sessions. A
  session with `judges: false` that posts `passed` or `changes-requested`, to `/verdict`
  or in a push of the type `verdict`, gets 422 `push_check_failed` with `Record escalate or
  no verdict: a later workflow of the stage judges this work.`; `escalate` passes. While no
  session runs, such as in a setup command or between two sessions, every verdict gets
  422 with `Post the verdict from a session of the run.`, `escalate` too. For such a
  session and in that state, a push body that has a member twice or is no push gets 422,
  and so does a path that spells `/verdict` or `/artifacts` with a trailing or doubled
  slash: line 1 is `Send the POST to the run's /verdict or /artifacts path.` and line 2
  is `The path of the POST is another spelling of it.` Forager cuts a query and decodes
  percent-escapes before it passes the path, so only the slash spellings reach the check;
  the check stops the other spellings too. A workflow with no entry in the stack's table
  judges. A push check that a home declares stops a path that spells `/artifacts` in
  another way with the same 422. See docs/run-code.md, §The verdict of a session that does
  not judge.
- Before the push after a session of a write run from a run code, `qory run` checks the
  target's commits when its head is past the session's start, on a fresh clone
  that has no ref or hook the agent wrote. For a workflow with a `plan`, the scope check
  that a module declares for the plan type runs in the push checks' container with
  `--base <session start> --artifacts <launch snapshot>`; a workflow with no `plan` may
  commit no file outside `.qory/`. A failure stops the push: exit 1, a
  changed file with no plan, and a check past 30 seconds end `push_scope_refused`; exit 2
  or 3 and a home with no scope check for the type `harness_invalid`; a failed clone
  `repository_check_failed`; and a failed engine `machine_setup_invalid`. See docs/run-push.md,
  §The scope check before the push.
- Each session of a run from Qory Apiary gets a launch snapshot: the newest version of its
  plan type that is neither cancelled nor a withdrawal and the approved version of each
  other type, in the run directory and in `start-artifacts/` of the read-only inputs
  folder. A fetch that fails stops the session with `run_api_failed`. `inputs.json` has
  the snapshot's folder in `qory.start_artifacts` and the start commit of each repository
  of the run in `qory.start_commits`. Session 1 writes
  `inputs.json` after the branch switch and the setup. A session whose workflow has a
  `review_group` gets the newest version of every
  plan type that any workflow of the stack declares in `plan`, not only the plan type of
  the session's workflow.
- `qory.workflow` in the `inputs.json` of a session of a run from a run code: `judges` is
  `false` when the session's workflow has `judges: false`, `true` otherwise, and `name` is
  the workflow of the session, such as `{"judges": true, "name": "plan-implementation"}`. A run
  with no run code has the member when its prompt starts with the skill or command of a
  workflow in the composed stack's `workflows` table, such as
  `qory run -- /workflow-write-acceptance-checks 123`; only the first command
  counts. qory also reads the command after the runtime's flags, such as
  `qory run -- --model opus /workflow-x 123`, but put the command first after `--` (after
  `exec` for Codex; for OpenCode, pass `--command <name>`) and the runtime's flags after
  it, such as `qory run -- /workflow-x 123 --model opus`. Three kinds of flag before
  the command leave the run with no member: a flag that takes several words, such as
  `--add-dir a b` for Claude Code, also takes a command right after them; a flag whose
  value is optional, such as `--resume` for Claude Code, takes a command right after it as
  its value; and qory reads a flag that it does not know as a flag with no value, so the
  flag's value counts as the prompt. A person's run gets the member in the `inputs.json`
  of its composed home, with no path of the file in its prompt. A run on a runtime with no
  headless start never gets the member. See docs/run-code.md, §What the run takes from the
  response.
- A later session of a run of several sessions whose workflow declares `access: read` and
  a `review_group` joins a run at `write` as a review join: the workspace is read-only for
  that join, the agent's arguments end with
  `--tools Read,Grep,Glob,Skill,Write,Agent,Bash`, the Claude Code settings allow four Bash
  rules (the checks script, `<helper> run verdict *`, `<helper> work-item show *` and
  `<helper> artifact pull *`), a Read rule for the copy, the `review-session/` inputs
  folder, the reports folder and `/tmp/qory-artifacts`, which are also in
  `permissions.additionalDirectories`, and an Edit rule for the reports folder alone, with
  no rule for `destination`, `artifact push`, other `work-item` commands or an Edit of
  `/tmp/qory-artifacts`, and qory removes the setup container first. The settings also
  set `disableSkillShellExecution` to `true`, over a `false` of the harness, so a
  reviewer that loads a skill runs none of the skill's `` !`command` `` lines: Claude
  Code checks those lines against the Bash rules of the session, also for an agent with
  no Bash. They set `disableBundledSkills` to `true` and `disableAutoMode` and
  `permissions.disableBypassPermissionsMode` to `disable`, over the values of the
  harness. The join has no
  `qory.outbox`. The session has no push step, stores no output, and runs no full suite.
  The next session joins writable again and pushes. Any other later
  session whose access differs from the run's level, including a read session in a run at
  `write-no-push`, still stops the run, with `run_documents_invalid` and `Workflow
  <workflow> needs <access> access; the run has <access>; the code is used`. See
  docs/run-reviews.md, §A review session in a run that
  writes.
- A review join reads a fresh copy of the commit that the run pushed, in place of the
  checkout: qory copies the commit's files, with no `.git`, and the diff from the base
  commit of the review, in a container of the run's image, and checks them against the commit's
  ids. Before any check, the copy puts the objects of the pushed head and the base commit
  into a new git folder with no alternates, through `git pack-objects` and `git
  index-pack`, which hashes each object, and reads only that folder: an object of the
  checkout whose bytes do not have its id, in a loose file or in one of two packs that
  list one id, stops the copy. The join's working folder is an empty folder that qory
  makes, bound read-only, so the runtime finds none of the commit's `.claude`, `CLAUDE.md`
  or `.mcp.json` files there, and the copy is a second read-only mount. The join gets a
  new, empty reports folder, writable and owned by qory's user, whose uid is the wall
  user's. The three folders are named by the session's number. qory removes the copy and
  the working folder before the next session, and the reports folder when the run ends.
  `inputs.json` has `qory.review_session` with `commit`, `commit_folder`, the path of the
  copy, `diff`, `reports`, `suite_result`, and `build_report` when the stage has a
  `build-report` version. The round comes from the run API's `stage.round`. The session
  does not start, and the run closes `failed`, when its runtime or wall cannot run
  a review session, or when it has no suite result file of the pushed commit, no round, or
  a wall user whose uid is not qory's. These stops show the cause alone and end with
  `; the code is used`. The stops of a run with no wall or with `wall.setup: inside` end
  with `so the review did not start` in a review join, and
  with `so the run did not start` in a read run. See docs/run-reviews.md, §A review session in a
  run that writes.
- Reviewers judge a change to the project's agent settings files against the work item.
- A walled write run from a run code, at a checkout or working folder that is your home
  folder, qory's state directory or contains one, stops with `The folder <folder> is your
  home folder, so the run did not start`, then `A write run from a run code binds the
  folder into the agent's container; the code is used`. The line was one sentence that
  started with the fix.
- The after step of the full suite prints the line `qory-suite-head <commit>` before the
  suite's command runs. A review join compares the pushed commit with the commit of that
  line, which qory reads from `events.jsonl`, and not with the status file, which the
  suite's code can write. qory takes the commit from the first line of the after step's
  standard output alone: a marker on standard error or on a later line does not count, and
  the script's git reads no global or system configuration and prints nothing to the step's
  standard output, so a file name or a filter of the commit cannot print a marker. Each git of the
  script has `GIT_NO_LAZY_FETCH=1`, `protocol.allow=never` and a `GIT_ALLOW_PROTOCOL` with a
  random name (`file` for the clone, whose upload-pack gets the name), so a workspace with
  a promisor remote and a missing object runs no program of its configuration before the
  marker, also on a git that does not read `GIT_NO_LAZY_FETCH`. Git 2.45.0 and later read
  it, and so do the security releases of 2024-05-14, 2.39.4, 2.40.2, 2.41.1, 2.42.2,
  2.43.4 and 2.44.1. Each also has `core.useReplaceRefs=false` and
  `core.commitGraph=false`, so no replace ref or commit-graph of the workspace changes the
  commit that the read of HEAD returns. A review join stops when the run has no such line.
- The full suite writes a suite result file for each session whose after step ran a suite:
  `review/suite-<n>.json` in the run's folder, a new file for each session, in a
  folder that no session can write. It has `exit`, the exit status of the suite, and `output_tail`,
  the last 200 lines of the last 256 KiB of the after step's output, read from
  `events.jsonl`, cut at the start of a line. When no line with text starts in the last
  256 KiB, since they are part of one long line, line breaks, or both, `output_tail`, and
  the proof of the finding `suite`, is `No line with text starts in the last 256 KiB of
  the suite's output, so qory shows none of those bytes.` `qory run` keeps the path, the
  commit of the marker line and how the suite ended for the next review session. A session
  with no suite because of a cause before the after step keeps the record before when HEAD
  is still the commit of the record's marker line. What qory posts and prints for the
  suite does not change. See docs/run-checks.md, §The full suite.
- A walled session whose `--mount` or `wall.mounts` is at or inside the read-only inputs
  folder stops before its setup: a run from a run code with `machine_setup_invalid`.
- Behind a wall, qory must run as an ordinary user whose uid is the wall user's uid. A
  walled run whose qory is root, or whose `wall.user` has another uid than qory's or is not
  `<uid>` or `<uid>:<gid>` in digits, such as a name, closes `failed` with
  `machine_setup_invalid` before any container starts. An empty `wall.user` is qory's
  uid:gid.
- A run from a run code whose step fails closes `failed` with an end code as the reason,
  where it closed with no reason before: `push_credential_missing` for a run configuration
  with no push credential, `push_refused` for a push that got 403, `push_not_recorded` for a
  push that Qory Apiary did not record, and, for a run that builds its target's image,
  `build_config_missing`, `build_config_refused`, `build_commands_failed`,
  `build_platform_failed`, `prebuilt_image_too_large` and `environment_image_missing`.
  The codes are the end codes of the run outcome contract of the integrations repository.
  The line qory prints has the cause alone. When the next-session request gets a refusal
  or a status below 500 other than 429 with no coded refusal, from Qory Apiary or the
  gateway, or no answer, the run closes `failed` with `next_session_failed`. An output
  that fails its read, fill, schema, size or push check, before or after the push, or
  before any version is stored in a run with no repository, closes the run `failed` with
  `outputs_invalid`. A call from qory to the run API that fails closes the run `failed`
  with `run_api_failed`: the read of the work item or of its versions, the store of an
  output, the fetch of a push check, and the post of the suite's verdict. Any other end
  code of the failure comes first, and a call that a stop or a time limit cuts closes the
  run as before.
- `qory destination clone <id>...` clones destinations of a run inside its session: each
  id from `destinations` in `$QORY_HARNESS_HOME/inputs.json`, at depth 1, through the
  wall's proxy, into `/tmp/qory-destinations/<system>/<path>`. It prints one line per id,
  the id and the folder, and clones a destination once per session, at most 100 per
  session. See [Clone a destination](docs/run-work-item.md#clone-a-destination).
- A factory's `process.yaml` may register the JSON Schema of a run's type settings, the
  settings of the workspace type that Qory Apiary sends as `type_settings` in the run
  documents: `type_settings: {json_schema: {…}}`. qory checks the schema as it checks the
  `json_schema` of an artifact type, and the patterns of both count toward one limit of
  16 MiB for the file. A schema that does not compile stops the command with
  `Fix json_schema of type_settings so that it compiles as a JSON Schema.` and the file
  on the last line. See "Type settings" in `contracts/harness/v1/README.md`.
- `qory run` from a run code whose documents set `shared_run` runs one session after
  another, until Qory Apiary ends the run. After each session, once the suite's result is
  posted and the push step passed, qory sends the next-session request, and joins the next
  session with its workflow, runtime, model settings, model key and time limit. Each
  session's harness is composed from the run's sources at session 1's commits, with the
  configuration that session 1's compose read, every key of it: a later compose does not
  read the configuration files again, so a `qory.yaml` that a session writes, such as one
  with `harness.tiers`, changes no key of the configuration of a later session; a runtime
  is installed once per run, at the version the stack pins, with npm's signature checked
  as for session 1; a Codex session gets a new Codex home; each push step stores the
  session's outputs. In a home that the run made, a later session's compose
  keeps that session's runtime alone. A home from `--home` or `harness.home` keeps every
  runtime composed in it, so a later Codex session there gets no tier models when the home
  also has another runtime's tree. The route to qory serves the session that runs, and the
  harness report lists each session's runtime and tiers in `sessions`. qory sends the
  request again for 10 minutes after no response, a refusal of the gateway's, Qory Apiary's
  refusals with a status of 500 or above, and `rate_limited`. Qory Apiary's `run_ended`
  closes the run as the session ended. Any other refusal of Qory Apiary's, and a status
  below 500 other than 429 with no refusal, close it `failed`, exit 1, with the end code
  `next_session_failed` and the cause alone: `qory run: The next-session request after
  session <n> failed.`, then the status and the message of Qory Apiary or the gateway. The
  steps before a later session need a wall and no container of the run kept, and past the
  setup's limit they close the run `cancelled` with `timeout`, exit 124. In such a walled
  run with a run API, Forager's forwarder checks the POSTs from behind the wall to the run
  API from session 1 on, also before any session has push checks: the forwarder then passes
  one request per connection through the wall, and a POST to the run API with a body needs
  one `Content-Length` and no `Transfer-Encoding`: a chunked body gets a 400.
- The agent of a walled run gets `QORY_SESSION`, the session's number from 1, which Forager
  sets at each join: `qory run agent-env` keeps the name, as it keeps `QORY_RUN_ID`.
- In a home composed for codex alone, a Codex agent with a tier gets the tier's model as
  `model` and its effort as `model_reasoning_effort` in `agents/<name>.toml`. An effort
  outside `none`, `low`, `medium`, `high`, `xhigh`, `max` and `ultra` stops the compose
  with exit 2 and these two lines, which an effort outside the values of claude and
  copilot agents also gets:

  ```text
  Set tier <t>'s effort to one of <values>.
    Tier <t>'s effort is <v>, which is not an effort of <runtime> agents (from <file>)
  ```

  A home composed for codex and another runtime writes no tier into the Codex agents,
  since one tier map serves every runtime, and prints this `skipped` row:

  ```text
  skipped  tier <tier> for codex  (qory writes tiers into codex agents only in a home composed for codex alone; …)
  ```
- A Codex run without a wall runs the harness's hooks. Codex skips a hook of
  `$CODEX_HOME` with no error unless `hooks.state` has its hash, so the home's
  `config.toml` has a `trusted_hash` for each `command` hook of `hooks.json` and
  `config.toml`. An `mcp_tool` hook, and a hook with U+2028 or U+2029 in its command,
  status message or matcher, gets no hash, and the compose prints
  `skipped  hooks.<event>[<group>].hooks[<hook>] in <file> for codex` for it. A
  `CODEX_HOME` set in `harness.launch.codex.env` points Codex at a home other than the
  one in the keys of the hashes, and Codex skips the hooks. See "Hooks on Codex" in
  `docs/harness.md`.
- A stack pins the version of a runtime that `qory run` installs:
  `runtimes: {codex: {version: 0.167.2}}` in a `qory-stack.yaml` or in the harness
  section of the checkout's `qory.yaml`, whose pin of a runtime wins over the base's. A
  runtime that no layer pins installs its latest version, as before. The run reads the
  pinned version from the registry's runtime cache, the tag `<version>`, or from npm,
  the version's document, with the same signature and checksum checks. qory stops with
  an error on a version that does not start with a digit, `latest` among them, a version
  with `+`, a version longer than 32 characters, a version that YAML reads as a number
  or a date, such as an unquoted `2.1`, and a runtime other than `claude` and `codex`.
  qory stops with an error on `harness.runtimes` in the user's `qory.yaml` or
  `harness.yaml`, and in an ancestor's `qory.yaml` or `harness.yaml` that discovery or
  `-f` selects to compose; in another ancestor's file, qory leaves the pin unread. A
  pinned version that the registry does not have stops the run before its session with
  `Set runtimes.<runtime>.version in <file> to a version the registry has.` and the
  cause, `The registry has no <runtime> <version>.`; `<file>` is the checkout's
  `qory.yaml` or `harness.yaml` for a pin of a base fetched over git. A dispatched run
  prints the cause alone.
- A write workflow of a stack may set `plan` to an artifact type, such as `build-plan`:
  the type whose launch version sets what the workflow's session may push. A module
  declares the scope check of a plan type in `scope_checks` in its `qory-module.yaml`: one
  command for each type. `qory harness compose` ends with an error when the `plan` of a
  workflow is not an artifact type, when a workflow with a `plan` has an access other
  than `write`, and when no module of the base stack declares a scope check for the type
  of a `plan`. A module that a checkout adds to the base declares none that counts.
  The push step of `qory run` runs the scope check of the plan type.
- A skill with the frontmatter keys `notes_for` (a role or a list of roles) and `paths` (one
  glob or more from the checkout root) is a note. The compose exits 2, with the fix as
  line 1, for a note with any of these:
  - a `notes_for` that is no role or list of roles;
  - a role that no agent fills;
  - no `paths`, or `paths` with an empty glob;
  - a `paths` value that is no string or list of strings.
  Note `paths` use the glob form of agent `paths`. The home has `role-notes.json`, always
  written, with one row per note: `name`, `roles`, `paths`, `module` and `layer` (0 for a
  module of the checkout's `qory.yaml`, 1 for a module of its base stack). Rows are sorted
  by `layer`, 0 first, then by module in stack order, then by `name`. With no note it is
  `{"notes": []}`. It is not the `notes.json` of a push check. See "Notes" in
  `docs/harness.md`.
- `qory artifact push --decision <note id>` sends the id of the person's note that asked
  for the version, such as a request for changes, a move or an escalation, as `decision`
  in `POST artifacts`. A withdrawal takes it too. `qory artifact push` exits 4 for a 422
  `unknown_decision`, with the fix on line 1. Outside a run, the store keeps no decision.
- `qory run verdict` proposes a track for the work item: `--track <id>` is the id of a
  track that the gate of the run's stage offers, and `--track-reason <text>` is the
  reason, one sentence on one line of 1 to 300 characters. Pass both or neither. A track's
  id is lower-case words joined by hyphens, at most 40 characters. A track is the `id` and
  the `reason`. A mistake in the id, the reason or the pair exits 2, with the fix on line
  1; nothing is sent or kept. Line 2 of the error for a wrong id shows the id quoted and
  cut to 40 characters, or, for an id that contains a key or a code, such as `qrk_`, a
  phrase in its place, as for `--decision`. Outside a run, the kept `verdict.json` has
  the track. `qory run verdict` exits 4 for every 422 `invalid_artifact` from Qory
  Apiary, such as a track that the gate does not offer, a point about a question that is
  not open, or a verdict that breaks the schema. Line 1 of the error is the fix, with at
  most 98 characters, and Qory Apiary's text follows on line 2. `qory artifact push`
  still exits 1 for `invalid_artifact`. See The verdict format in
  `contracts/harness/v1/README.md`.
- After each push of its push step, qory reports the repositories the push moved to Qory
  Apiary, one entry for each repository with `system`, `path` and the full head commit, in
  push order, at most 64 in a call and at most 65536 bytes in a body. qory sends the report
  over the link of the run's gateway, which forwards it to `POST
  /v1/runs/<id>/pushed-commits`. A push that moved no repository sends nothing. Each send
  waits at most 65 s (the gateway waits 60 s for each call to Qory Apiary), not counting a
  reopen of the run. A repeated report is safe: Qory Apiary records the same commit for the
  same run, system and path once. qory sends a call again after a send with no response, a
  status of 500 or above (the gateway's 502 `apiary_unavailable` and 503 among them)
  or a 429, after 1, 2 and 4 seconds, then every 8 seconds, for up to 2 minutes. On 409
  `run_ended`, or when the gateway returns 410 because the run ended during the call, qory
  pushes nothing more and starts no later session, and the run closes with the end that was
  recorded. qory prints `qory run: Qory Apiary ended this run, so qory pushes nothing more
  and no later session starts.` when Qory Apiary ended it, and `qory run: The run ended
  (<code>), so qory pushes nothing more and no later session starts.` for a 410 of the
  gateway, with its code `run_closed`, `stopped`,
  `session_lost` or `batch_refused`. A second line follows: `qory run: The last push is on
  the branch, and Qory Apiary did not record it.` On any other 4xx status, the gateway's 413
  `payload_too_large` among them, or when the retries are used up, the run ends `failed`
  before the next session with `qory run: Qory Apiary did not record the last push.`,
  then `  qory pushed <commit> to qory/<work item id>.`, then `  Qory Apiary returned
  <status>: <message or code>`, or `  The gateway returned <status>: <code>` for a status
  that the gateway returned.
  When the run is already closed and Forager sends nothing (`session.ErrRunClosed`), qory
  sends the call once and prints the same two lines as for a 410 with the code `run_closed`.
  qory sends no end code for it, because the run is closed.
- A stack's workflow may set `tier` to `light`, `balanced` or `thinking`, which names the
  main session's model and effort for a dispatched run. Any other value refuses the
  stack. `qory run` does not read it.
- The `agent` image has the Node packages `typescript` 5.9.3, `libpg-query` 18.2.4,
  `parse5` 8.1.1, `postcss` 8.5.33 and `postcss-scss` 4.0.9 in `/opt/qory/parsers`. The
  folder belongs to root and no other user can write to it. A script loads a package with
  `require('/opt/qory/parsers/node_modules/<package>')`. See
  Qory's images in `docs/run.md`.
- The image a run builds for its target has Chromium at `/usr/bin/chromium`, with Noto's fonts, `ffmpeg`
  and `ffprobe`, and the same Node parsers in `/opt/qory/parsers`, whether the target
  starts from a prebuilt development container image, such as
  `mcr.microsoft.com/devcontainers/base`, or from one the configuration builds. On a
  Debian base, `apt-get` installs Chromium. On Ubuntu 22.04 and 24.04, `amd64` and
  `arm64`, qory downloads Chrome for Testing 161.0.8219.4, the Chromium of Playwright
  1.66.1, from `storage.googleapis.com`, checks its sha256 sum and extracts it to
  `/opt/qory/chromium`, because Ubuntu's package is a snap. qory copies the parsers from the `prebuild` image, and `node` from it
  when the base image has none. It prints `build: added the Docker engine, Chromium,
  ffmpeg and the parsers in <time>`. See `docs/run-target-image.md`.
- A run takes the lower of its workflow's `access` and `access` in its documents, in
  the order `read`, `write-no-push`, `write`. A workflow's `access` in a stack takes
  `write-no-push` in both schemas and in the stack check, and documents may have it. A
  `write-no-push` run has a writable checkout, no push step after a session and no
  outbox, and stores no output. With no wall, it stops with `write_needs_wall`. The error
  for another workflow value now starts
  `Set workflows.<name>.access to a valid level.`
- Every run of Codex installs Codex before its session, as a run of Claude Code installs
  Claude Code: from `shared/runtimes/codex` in the runtime cache of the pool's registry,
  or of `pool.registry`, or else from npm, where it reads the dist-tag `latest` of
  `@openai/codex` and the version `<version>-linux-x64` or `-linux-arm64` of the same
  package. The registry's layer is npm's tarball, unchanged. qory extracts the whole
  folder `package/vendor/<x86_64 or aarch64>-unknown-linux-musl/`, in its layout, as
  `<runtimes>/codex/<version>/`, so `bin/codex-code-mode-host`, `codex-resources/bwrap`
  and `codex-path/rg` are beside `bin/codex`, each mode `0755`, and prints `qory run:
  installed codex <version>`. A tarball without one of them, or with an empty one, stops
  the run with `Update qory.` and the missing file. A version's folder without one stops
  the run with `Remove the version's folder once no run uses it, then run again`. The
  session starts `bin/codex`, and behind a wall Forager mounts the version's folder
  read-only at `/qory/runtime/codex`. Before, a session of Codex started
  the program from the image, which no agent image has.
- A run from a run key or a run code whose runtime's install fails prints the cause of
  the failure alone, such as `qory run: npm has no signature of claude 2.1.320`, with no
  fix line: Qory Apiary shows that output, and the fix line, such as `Update qory.`,
  advises a person who runs qory. A person's run prints the fix line, then the cause. The
  refusals of a registry's token realm state the cause in full: `The pool's forager.yaml
  sets no gateway.server.url, so qory cannot check the registry's token realm <realm>.`
  and `The registry's token realm is`, then `<realm>,` and `and the instance's token
  route is <url>/registry/token.` on indented lines. A long value in a cause, such as a
  URL, a checksum or a path in a tarball, is on a separate indented line. An install
  error that was one line, such as `Run again: the run's host proxy has no http URL`, has
  a fix line and a cause line, so a run from a run key or a run code prints only `the run's
  host proxy has no http URL`.
- Every install of a runtime checks npm's signature of the version before it reads the
  tarball, with npm's public keys built into qory: from npm, `dist.signatures`; from a
  registry's runtime cache, the layer's annotation `dev.qory.runtime.signatures`. A
  missing or bad signature stops the run with `Check the source of <runtime>'s
  releases.`; a signature only by a key qory does not have stops it with `Update qory.`;
  a signature only by an expired key stops it with `Pin a newer version of <runtime>.`
  for a pinned version, and with `Check the source of <runtime>'s releases.` with no
  pin. A layer without the annotation stops it with `Ask Qory Apiary's instance admin to
  check the registry's runtime cache`.
- Every run of Claude Code installs the runtime's program before its session: from the
  runtime cache of the pool's registry, or of `pool.registry`, or else from npm, through
  the run's host proxy when the run has one. qory reads the registry's `newest`, or npm's
  `latest`, on every run, checks npm's sha512 checksum before it extracts only
  `package/claude` into `<runtimes>/claude/<version>/bin/claude`, reuses a version's
  folder, and prints `qory run: installed claude <version>`. The runs of a pool share one
  runtimes folder in the pool's folder. Each run holds its version until it ends, and
  each install removes older versions that an install made, and temporary entries, that
  no run holds. It also keeps a version's folder that a running container mounts, listed
  by the wall's engine program or else `docker`, and removes no version's folder when that
  program fails; a machine with no `docker` has no running container. Two runs that need
  one version read its tarball once. A 503 or 429 from the registry is retried until the
  registry returns the file or the run ends, with the limit of the steps before the
  agent's start, a cancel or SIGTERM. At the first retry, and every 5 minutes after,
  `qory run` prints `<host> has not returned Claude Code <version> (503); check
  pool.registry`, with `no response` in place of
  the status when the request got none, and without the version while the run does not
  know it yet. A request waits at most 30 seconds to
  connect, 30 seconds for the TLS handshake, 60 seconds for the response's headers and
  60 seconds for the next byte of a body. A run with no registry whose policy does not
  allow `registry.npmjs.org` stops with the fix first. The run-code file of a pool has
  the lines `registry <host>`, `apiary <url>` and `runtimes <folder>`, and `qory run`
  stops for a host that is not letters, digits, `.` and `-` with an optional port. The
  registry's token realm must be `/registry/token` on the scheme, host and port of the
  instance, which a run from a run code reads from the line `apiary <url>` that `qory run
  pool` writes from its `gateway.server.url`, and any other run from its
  `gateway.server.url`. See The runtime's program in `docs/run-runtimes.md`.
  With a registry, `qory run pool` stops at start, before it claims a run, when
  `gateway.server.url` is not an address a run takes: `https`, or `http` on loopback,
  with a host and an optional port alone. The first line contains `gateway.server.url`.
  Before an install, `qory run` stops with `Run chmod go-w <path>, then run again` for a
  runtimes folder, or a `<runtimes>/claude` that existed, that its group or others can
  write, with `Replace <path> with a folder` for a link at either, and with `Give <path>
  to root or to the user that runs qory` for a folder that neither owns. It checks no
  folder above the runtimes folder. An instance address with a path, such as
  `https://apiary.example/base`, stops the run, and `qory run pool` at its start: the
  token route is on the instance's host alone.
- On Codex, an agent whose `tools` key lists none of `Read`, `Grep`, `Glob`, `Bash` and
  `PowerShell` gets `[features]` `shell_tool = false` in its agent file, so it has no shell.
  Codex reads files through the shell, so an agent that lists `Read`, `Grep` or `Glob` can
  also run commands there. An agent with no `tools` key keeps the shell, and one whose
  `disallowedTools` key lists `Bash` has none. An agent without write tools can still
  write files through Codex's `apply_patch` tool.
- A run of a work item works on the branch `qory/<work item id>`, at the head of the
  version of the target's artifact that its stage starts from. The harness still comes from
  `target_version`. A commit on the branch reaches a run's harness after you merge the
  branch into the target's default branch, the branch that its `HEAD` points to. Qory
  Apiary reads `target_version` there, so the next run's `target_version` contains the
  commit.
- A write run of a work item ends with a push step: qory commits what the agent left,
  pushes each repository with new commits to `qory/<work item id>`, and stores a version of
  each output that the session wrote to the outbox. The next run in the same stage starts at
  that commit. A session that failed, timed out or was cancelled gets the same step, its
  commit shows how it ended, and it stores no output. The next run starts at the newest
  commit of the version's run that a version of that run confirms, and a version with a later
  withdrawal of its artifact that is not cancelled confirms none. A commit that a later
  session of that run pushed with no version is skipped, and the next push replaces it with a lease, unless
  a commit of a run that nobody cancelled lies between the start commit and it, except the
  commits that count as a cancelled run's. See The push step of a write run in `docs/run-push.md`.
- A skill reads its work item and stores what it made with `qory work-item show`, `qory
  artifact pull`, `qory artifact push` and `qory run verdict`. In a run they use Qory
  Apiary through the gateway, at `QORY_RUN_API`. Outside a run they use the checkout's
  `.qory` directory. `qory work-item show` exits 3 with no work item, and `qory artifact
  push` exits 4 for a type or a limit. `qory run verdict escalate` needs `--points
  <file>`, a JSON array of 1 to 20 points in the verdict format, and the other verdicts
  take no `--points`; qory checks the file before it sends or keeps the verdict, and a
  file that breaks a rule stops the command with exit 2. In a run that cannot write its
  checkout, such as a read run, `qory artifact pull` and `qory artifact push` keep their
  files in `/tmp/qory-artifacts`, and `pull` prints that directory. In a run, `pull`
  prints a whole path. A folder at `/tmp/qory-artifacts` that another user owns, or whose
  mode has a group or other bit, stops both commands with exit 1. See Commands of a work
  item in `docs/run-work-item.md`.
- Every command that reads the configuration checks the `process.yaml` at the folder
  root of each module that `exports.modules` lists: its fields and their limits, that
  `stack` is one of `exports.stacks`, and that the stack declares each workflow the
  process runs. See §Exports in `contracts/harness/v1/README.md`.
- List the artifact types a factory's workspaces use with `artifact_types` in its
  `process.yaml`: a standard type by its name alone, a custom type with `base_view`,
  `size_limit`, `max_files` and, for `base_view: structured`, `json_schema`. Every command
  that reads the configuration checks each entry and compiles each `json_schema`. See
  Artifact types in `contracts/harness/v1/README.md`.
- Mark an artifact type that Qory Apiary delivers to the target with `deliver` in
  `artifact_types` of a factory's `process.yaml`: `send`, `end_of_run` or `after_gate`. Only
  a custom structured type has `deliver`, with a `size_limit` of at most 786432 bytes and a
  `json_schema` whose top-level `target` is the primitive `reference`. A top-level property
  can have `x-qory-fill`, which qory fills from its push. Every command that reads the
  configuration checks `deliver` and the marks. See Artifact types in
  `contracts/harness/v1/README.md`.
- A run from a run code takes `deliver` from the run documents alone: a type that they list
  is delivered with their `send`, whatever the composed harness's `process.yaml` has. A
  write run of a work item whose documents deliver a type that the composed `process.yaml`
  does not define stops before its session: `Define <type> in the harness's process.yaml:
  the run documents deliver it.` At the
  level `write`, the compose step prints one line for each type whose `send` differs from
  `deliver` of the composed harness's `process.yaml`, such as `qory run: deliver:
  pull-request at end_of_run from the documents; harness has after_gate`. Documents that
  list one type twice in `deliver` stop the run: `update qory, or ask an instance admin of
  Qory Apiary:`, then `the response to the run code does not pass qory's checks: it breaks
  documents.schema.json; the code is used` on line 2, and `deliver lists <type> twice` on
  line 3. See
  What the run takes from the response in `docs/run-code.md`.
- A stage's outputs reach the session in `outputs.json`, beside `inputs.json` in the
  inputs folder, mode 0600, and in the composed home, mode 0644: the stage's outputs in
  order, each with `type`, `required` and `schema`, the type's `json_schema` with the
  primitives written out, or `null` for a type that the composed `process.yaml` does not
  define. A stage with no output, and a run with no run API, have `[]`. See The outputs of
  a session in `docs/run-push.md`.
- A session writes each output to the outbox, the folder whose absolute path `inputs.json`
  has as `qory.outbox`: `.qory/outbox` of the checkout, or of the working folder of a run
  with no repository. A run with no outbox has no `qory.outbox`. After a session
  that succeeded, the push step reads each output of the stage, sets `target` of a type
  that `deliver` of the run documents lists, fills the marked members from the push to the
  target's repository, checks the file against the type's schema and, for a delivered
  type, against 786432 bytes, the most that the next run reads, runs the type's push
  check, stores one version, and removes the version's files from the outbox. The version of a
  delivered type goes to the artifact `t-` and the first 32 hexadecimal digits of the SHA-256 of the target's `collection`; any other
  type's to `main`. qory checks an output that exists, and Qory Apiary checks that the
  required ones exist when the stage's last session succeeds. qory reads, fills and checks the
  outputs before the push with the local head, so an output that fails pushes nothing and
  closes the run `failed` with `outputs_invalid`, and again after the push. qory removes
  the outbox before each session, so an output that a failed session or an earlier run
  left is never stored; a `.qory` that is a link stops the run with `Remove .qory/outbox,
  then start the run again: a session starts with no outbox.` A type of the outputs or of
  `deliver` whose `json_schema` does not convert to JSON stops the run: `Report the run to
  the instance admin of Qory Apiary: an output's schema does not convert.` A run with no
  repository stores its outputs alone, in the step `store the outputs`. See The outputs of
  a session in `docs/run-push.md`.
- A module can declare checks for the files of an artifact type with `push_checks` in
  `qory-module.yaml`: each item has `type`, `command`, a program in the module and its
  arguments, and optional `reads`, the other artifact types the check reads. The checks
  are optional and set per module; a module without them pushes as before. The compose
  fails for a check of the type `verdict`, when two modules declare a check for one
  type, or when a program is not a file in the module, and writes the checks to
  `push-checks.json` in the home. A walled run with push checks stops before the agent
  starts with exit 2 when its `push-checks.json` cannot be read, and a walled run from a
  run code with push checks, and a home that `--home` or `harness.home` sets outside
  `qory` in your cache directory, stops at the compose with exit 2 when a read-write
  mount is at or inside the home. In a walled run, the
  check of a type runs before each push of that type reaches Qory Apiary, from inside the
  wall or from the push step: in a new container from the wall's default image,
  `--image` or `wall.image`, with no network, the wall's limits and the run's label, the
  home and the newest versions of the type and its `reads` read-only, beside the work
  item's notes in `notes.json`, `[]` for none. The image that the
  run's policy selects, such as one built from the repository's `.devcontainer/`, does not
  run the checks, so a change to the repository cannot turn them off. A run on a person's
  machine, with no run code, and with neither `--image` nor `wall.image` runs them in the
  run's image. A run from a run code with neither stops before the agent starts with
  exit 2: `This run has no default image for the push checks.`, and on the next line `Push
  checks run in the wall's default image; the code is used`. A walled run with push checks
  stops before the agent starts with exit 2 when the engine does not have the wall's default
  image: `Pull the wall's default image onto this machine, and run again: push checks run in
  it.` A check that does not pass stops the push with 422 `push_check_failed`, its fix line and
  its findings, and `qory artifact push` exits 4; so does a push that the check cannot read,
  such as a body that is not a push or two files that are one file on the machine. A check that
  did not finish stops the push with 503 `push_check_unavailable`, qory run writes the cause on
  its stderr, and the push exits 1. Outside a run, `qory artifact push` runs no check. See The
  module manifest in `contracts/harness/v1/README.md`.
- Version 1 of the acceptance criteria format,
  `contracts/harness/v1/acceptance-criteria.schema.json`: a `summary` and `criteria`, each
  with `id`, `text` and `check` (free text). A removed criterion has `removed` with its
  `reason`. It names no kind of work, so a workspace that does not produce software uses it
  as it is. Every criterion id has the form `ac-` and a number from 1 to 9999 with no
  leading zero. See The acceptance criteria format in `contracts/harness/v1/README.md`.
- Version 1 of the verification format, `contracts/harness/v1/verification.schema.json`:
  the `target_version` that was checked, the `matrix` of rows (`criterion`, `state` of `met`
  or `not_met`, `evidence`), and `model_families`. See The verification format in
  `contracts/harness/v1/README.md`.
- Version 1 of the questions format, `contracts/harness/v1/questions.schema.json`: every
  question of a work item and its answer or a run's decision, the file of the artifact
  type `questions`. The agent adds, decides, withdraws or reopens questions with `qory
  artifact push`, and Qory Apiary writes the answers. At most one option of a
  question has `recommended` set to `true`, and the outputs of a run that ends `passed`
  already follow it, unless it has a `proposal`. A decided question has `state: decided` and
  `decision` (`option`, `reason`, `run`, `at`), and at least one option and none with
  `recommended`; `decision` stays when the state changes. A question has `about`, what it
  is about: `{"work_item": true}` for the work item itself, or an output given as `type`
  and `name`, with `item` for one entry of it. `about` replaces `criterion`. An option may
  have `proposal`, the wording the agent proposes for a member to edit before sending, 1
  to 2000 characters, and only in a question about an output: with `about.item` it is the
  new wording of that entry, and with no `about.item` it is the wording of a new entry of
  the output.
  See The questions format in `contracts/harness/v1/README.md`.
- Version 1 of the review comments format,
  `contracts/harness/v1/review-comments.schema.json`: the members' review comments on a
  work item's artifact versions and the replies to them, the file of the artifact type
  `review-comments`. Qory Apiary writes the members' review comments and replies.
  A version that a run pushes only adds the run's reply to any of the open review
  comments, at most one reply to each, and closes each review comment it adds a reply to.
  A review comment's `on` is an artifact version (`artifact` and `version`) or the whole
  round of a run (`run`, the run's number). The artifact version form takes an optional
  `name`, the artifact's name when it is not `main`, and at most one spot: `screen`, a
  screen of a mockup, with an optional `element` of it (`words` and `selector`); `quote`,
  a sentence of the output; `criterion`, an acceptance criterion such as `ac-4`; or
  `file`, the name of a file in that artifact version. A review comment's text has 1 to
  4000 characters, a reply's 1 to 2000. See The review comments format in
  `contracts/harness/v1/README.md`.
- Version 1 of the proposal sources format,
  `contracts/harness/v1/proposal-sources.schema.json`: the file `sources.json` of a
  version of the artifact type `proposal`, with every source the run used to write the
  proposal and the reason for each. A source has an open `kind`, such as `page`, `record`
  or `file`, and a `ref` in the form that its kind needs. See The proposal sources format
  in `contracts/harness/v1/README.md`.
- Version 1 of the verdict format, `contracts/harness/v1/verdict.schema.json`: a run's
  verdict, the file of the artifact type `verdict`. With `escalate`, `points` lists 1 to
  20 points for a person, each with `text`, one sentence on one line, 1 to 500
  characters, and `action`: `answer`, with `question`, the id of an open question, or
  `run_again`. A `run_again` point may have `fix`, a line of 1 to 500 characters on
  how a person fixes it, which Qory Apiary shows after the point's text; an
  `answer` point has no `fix`. A `changes-requested` verdict may have 1 to 20 points,
  each with the action `run_again` or `go_back`; `qory run verdict` sends points with
  `escalate` and `changes-requested`. A verdict of any kind may have a `track`, with an `id` and a `reason` of 1
  to 300 characters, which Qory Apiary checks against the tracks of the run's stage;
  `qory run verdict` sends one with `--track` and `--track-reason`. The text member
  `gaps` is gone. See The verdict format in `contracts/harness/v1/README.md`.
- `-f` on `qory harness compose`, `qory run` and `qory worktree add` takes a stack by
  reference, `<https URL>#<ref>:<folder>`: qory fetches the folder as it fetches a git
  module and composes its `qory-stack.yaml`. `examples/hello` has one, so a run takes it
  with `-f https://github.com/qoryai/qory#<commit>:examples/hello`. Its empty
  `extending` block lets a harness section extend it.
- Start a run on a machine that a provisioner creates with `qory run --run-code-file <file>
  --gateway <https URL>`: qory redeems the one-use run code (`qecr_…`) in the file through
  the gateway for the run's run key and documents, and runs with that key, which stays in
  memory. The documents set the harness, the workflow, the runtime, the model settings
  and the inputs: qory composes the documents' harness, or the checkout's `qory.yaml` or
  `harness.yaml` when they contain none, and starts the workflow's skill or command, with
  the path of the inputs.
- A run from a run code starts its workflow on each runtime with a headless start:
  `claude`, `codex`, `gemini`, `opencode` and `cursor`; `qory image check` checks each
  runtime of Forager's `runtimes.json`.
- A run from a run code whose documents set `harness_hidden: true` composes a home with
  copies of every module's files in place of links, as a walled run does, and sets
  Forager's `HarnessHidden`. Forager then masks text that matches at least 3
  consecutive lines or 200 characters of a harness file, in the session's log and
  events. A link that leads out of a module stops the run, exit 1. See A hidden harness
  in `docs/run-code.md` for what is not masked and Forager's limits.
- Declare a workflow's access level with `workflows.<name>.access` in its
  `qory-stack.yaml`, `read` or `write`, and `read` when left out. qory stops on any
  other value.
- A run of a workflow from a run code sees the checkout read-only when `access` in its
  documents is `read`, or when its workflow's access in the stack is `read`, which is also
  a workflow that sets no access or that the stack does not declare. Forager binds the
  workspace read-only and the checkout's mount is read-only, so a write into the checkout
  fails with `Read-only file system`. On Claude Code, its settings also deny
  `NotebookEdit` and every edit under the checkout, allow the commands of a work item in
  Bash, with `Bash(/qory/qory artifact *)`, `Bash(/qory/qory run verdict *)` and
  `Bash(/qory/qory work-item *)`, allow reads and edits in `/tmp/qory-artifacts`, add that
  folder to `permissions.additionalDirectories`, and set `permissions.defaultMode` to
  `dontAsk`. Such a run gets no Docker daemon. Such a run with no wall or with
  `wall.setup: inside` stops after the compose, exit 1, and closes `failed` with
  `read_needs_wall` or `read_needs_setup_outside`. qory
  removes the setup container of such a run before the agent starts, so no process in
  that container runs while the agent works, and the agent cannot reach a service that
  the setup started. A removal that fails closes the run `failed` with
  `read_needs_setup_removed`. See §Read workflows in `docs/run-reviews.md`.
- See the fetch and the compose of `qory run` as steps in the run's record, each with
  its lines and its end: a failed step ends `failed` with the exit status of `qory run`,
  after its error line.
- Run the main agent at an effort value with `--effort` on `qory harness compose` and
  `qory run`, or `harness.effort` in your `qory.yaml`. qory passes the value as you
  wrote it, in the place the runtime's descriptor in Forager lists for the effort, and
  only a value the descriptor lists: for Claude Code, its `--effort` flag, with `low`,
  `medium`, `high`, `xhigh` or `max`.
- Map a tier to a model id for agents whose `model` is `${qory:light}`, `${qory:balanced}` or
  `${qory:thinking}`, with `--tier`, `harness.tiers` in your `qory.yaml`, or
  `harness.tiers` in the repository's `qory.yaml`.
- Give the agents of a tier an effort value with `--tier-effort <tier>=<effort>` on
  `qory harness compose` and `qory run`, beside `--tier <tier>=<model id>`.
- A compose for GitHub Copilot CLI writes the effort of an agent's tier into the
  agent file as `reasoning-effort`; Cursor, OpenCode and Goose agents run at the
  session's effort.
- `wall.images_allow` in forager.yaml: where a run's image may come from when the run's
  policy names one by a reference pinned by digest, a list of the prefixes of the
  references the machine runs. Without it, such a run is refused.
- `machine` in forager.yaml: the adapter that made the machine, such as `aws-ec2`, or
  `none`. `qory run` passes it to Forager, which reports it as `machine` in
  `dev.qory.run.started`, and `qory config` lists it.
- `wall.engine_proxy_file` in forager.yaml: the path of the file with the address and the
  password of the container engine's proxy setting, which the machine's start unit
  writes. The image step of a walled run then pulls the image through the run's proxy.
  `qory run` stops with exit 2 on a link, a file of another user, a mode other than
  `0400` or `0600`, or a file of another shape; no line contains the password, and
  `qory config` lists the path alone.
- A walled run whose policy names its image by a reference pinned by digest fetches the
  image in an `image` step of the run's record, after the compose and before the setup
  and the agent. Forager requests the image's manifest from its registry through the
  run's proxy, then the engine pulls the image, also when it holds it by that digest, so
  the run's policy must allow the registry's host. An image its registry does not have
  closes the run `failed` with `image_missing`, and an image whose user is root with
  `image_user_root`; `qory run` exits 1 with a line that starts with the fix.
- A walled run whose check of the image's manifest gets 401 or 403 closes the run
  `failed` with `image_access_denied`, a check that gets 429 with `image_rate_limited`,
  and a check that does not reach the registry or its token realm with
  `image_registry_unreachable`. `qory run` exits 1 with Forager's reason, which starts
  with the fix, and the code after it. For a run from a run code, the line ends with
  `; the code is used, so start the stage again from the work item in Qory Apiary`.
- `wall.setup` in forager.yaml: where the setup of a walled run from Qory Apiary
  runs, `outside`, the default, in a separate container of the run's image on the wall's
  network, or `inside`, in the agent's container before the agent.
- `gateway.run_limits` in forager.yaml: the most connections each run has open through
  the gateway at once, the requests it sends a second, and the requests it sends at once
  after a pause; 256, 50 and 200 unless set. A request past a limit gets `429 Too Many
  Requests`. `qory gateway`, and a `qory run` with no separate gateway, apply them, and
  `qory config` lists them.
- `gateway.stack_hosts` in forager.yaml: the hosts that each run's stack proxy
  reaches, each a lower-case host name, an IPv4 address or a `*.` suffix; none unless
  set, and with none the stack proxy reaches no host. `qory gateway`, and a `qory run`
  with no separate gateway, apply them, and `qory config` lists them.
- `gateway.lock_memory` in forager.yaml: on Linux, `true` keeps the memory of the gateway
  out of swap, in `qory gateway` and in a `qory run` with no separate gateway. It needs
  the locked-memory limit `RLIMIT_MEMLOCK` at unlimited, or the capability
  `CAP_IPC_LOCK`. On any other system, `true` stops the gateway.
- When to run without a wall, in `docs/run.md`: without a wall for an agent you start
  yourself on your machine; with a wall for a run that nobody watches, such as one that a
  work item or a schedule starts.
- `images/gateway`, an image that runs `qory gateway` as the user 65532, with no shell.
  A push to the branch `prerelease` publishes it, and the `agent` image, to private
  packages beside qory's, tagged `sha-<the commit's first 7 characters>`.
- A push to the branch `prerelease` publishes the `agent-docker` image to
  `ghcr.io/qoryai/qory-agent-docker-prerelease`, tagged
  `sha-<the commit's first 7 characters>`. The `prebuild` image of the same push is built
  FROM it by digest.
- `gateway.server.enrolment_code_file` in forager.yaml: a `qory gateway` with no access
  key waits until that file exists, enrols with the gateway's enrolment code (`qecg_…`)
  that Qory Apiary wrote there, as `qory access-key enrol` does, and starts. qory reads
  the file only when no user other than root and the one running qory may write it or
  its folders; a folder that root owns with the sticky bit set, such as `/tmp`, passes,
  since no other user may replace a file in it. qory never writes or removes the file.
  `qory run`, `qory run pool`, `qory run register` and `qory run end` stop with an error
  when the setting is there.
- A run from a run code whose documents set `target_version` fetches the repository at
  the target's `address`, its `system` and `path`, at that commit, by its id, in place of
  the head of its default branch, onto a local branch with the default branch's name and
  no upstream. When the documents contain no harness document, the compose reads the
  checkout's `qory.yaml` or `harness.yaml` as Qory Apiary checked it. Each of these stops
  the run before the compose, exit 1: a version that is not a commit id, and a commit that
  the server does not have or does not serve by its id. A target with no address, only an
  adapter's `collection`, is not fetched and does not use `target_version`, nor does a
  target on another system or a run with no `QORY_RUN_SYSTEM`.
- The harness section of a `qory.yaml` that defines a stack, without `extends`, may list
  `workflows`, with the keys and checks of a `qory-stack.yaml`, such as `access`. A
  section that extends a stack takes the base's workflows, and one that also
  lists `workflows` stops with exit 2, `remove workflows or extends: a harness section
  that extends a stack takes the workflows of its base`.
- A run from a run code composes a harness document with no `extends`, which defines a
  stack, for the run's runtime, `run_settings.runtime`, with the `access`, `plan` and
  `tier` of each of its workflows as the run documents set them.
- A workflow of a run code's harness document may have `judges` and `before_session`, and
  qory writes both into the stack that the run composes. `before_session` has `artifact`,
  `member`, `pinned_by` (`artifact` and `member`) and `pushed_by`. Before, qory dropped
  `judges` from the document, so every workflow judged; now, in a walled run, a session of
  a workflow with `judges: false` records the verdict `escalate` or no verdict.
- `QORY_STATUS_FD=<n>` makes `qory run` also write qory's lines, masked, to the open
  descriptor `<n>`: the `✓`, `✗` and `⚠` lines, every `qory run:` line, Forager's lines
  among them, and the last error line, an error of the flags included, each only when
  stderr shows it too, and none of the agent's output or of the lines of the build of
  the run's target image. The lines there have no colour. qory removes the variable from its environment and marks
  the descriptor close-on-exec. Linux and macOS only. See The run key from a run code in
  `docs/run-code.md`.
- Print a run's diagnostics document from Qory Apiary with `qory apiary run diagnose
  <run id>`, with the run's `rn_` id. qory signs the request with the diagnostics key
  in `~/.config/qory/apiary/<host>/` and prints the document to stdout only after its
  signature verifies under the server key pinned there. Pass `--server <url>` when keys
  for several servers are on this computer. See `docs/apiary.md`.
- List the runs on Qory Apiary with `qory apiary run list`, the last created first, one
  line per run with its `rn_` id, to pass to `qory apiary run diagnose`. `--workspace`,
  `--work-item`, `--workflow`, `--state` and `--since` select runs, `--limit` and
  `--before` page through them, and `--json` prints the list as Qory Apiary sent it. A
  run's line names the workflow that runs now or ran last, and `--workflow` finds the run
  by any workflow that it ran. The request is signed with the diagnostics key, and qory
  prints the list only after its signature verifies. Pass `--server <url>` when keys for
  several servers are on this computer. See List the runs in `docs/apiary.md`.
- Make and enrol that diagnostics key with `qory apiary enrol <server> <code>`, using a
  `qecd_` code an instance admin issues under Instance settings > Diagnostics keys in
  Qory Apiary. qory writes the key to `~/.config/qory/apiary/<host>/` and never to
  `forager.yaml`. If the command stops after Qory Apiary enrolled the key, the same
  command finishes the enrolment without sending the code again.
- Leave an entry out of a module of the stack you extend: in the harness section of
  `qory.yaml`, list the module by its name with `exclude` alone, such as `{name: core,
  exclude: {skills: [analyze-request]}}`, and a module of your repository can ship that
  entry instead. This works for a module the stack lists by `name` or by the `module` its
  source selects. The exclude lists entries of the kinds the stack's `extending` block
  lets your modules ship. A collision with an entry of such a module prints that exclude
  in place of `rename yours`. See Leave out an entry of a delivered module in
  `docs/harness.md`.
- A module fills a role with `provides` in its `qory-module.yaml`, by kind and then by
  role: `provides: {agents: {developer: typescript-developer}}` makes a workflow skill's
  `${qory:agents/developer}` the agent `typescript-developer`, with no `bind` in the
  checkout. A role's name comes from the base's `bind`, then the modules' `provides`,
  then the checkout's `bind`, each replacing the one before. Two modules that provide one
  role with different names stop the compose unless the checkout's `bind` sets it. A
  provided entry that an `exclude` leaves out provides nothing, and a module appended to
  a base provides only the kinds the base's `extending.kinds` lists.
- `roles` in a module's `qory-module.yaml` lists the roles its documents reference, by
  kind and then by role, each set to `one`.
- The report has `roles`, each role with the entry that fills it and `from`: `base`,
  `provides <module>` or `bind`. `bind` in the report contains provided roles too, so
  `qory harness launch --json` and `--address` print them. The Bind table that
  `qory harness inspect` and `qory harness compose --dry-run` print has a third column,
  `from`.
- A group role is an agents role that several agents fill, so each module of a stack
  can add one. A module declares it with `roles: {agents: {reviewers: many}}`, and each
  module adds its agents with a list: `provides: {agents: {reviewers:
  [python-reviewer]}}`. The members come from the base's `bind`, then the modules'
  `provides` in module order, each once; a list in the checkout's `bind` replaces them,
  and an `exclude` leaves one out. `${qory:agents/reviewers}` in a document's body becomes
  the members' names joined by `, `. A role that no module declares `many` keeps one
  agent, and two modules that provide it still stop the compose. The report has one
  `roles` row per member, with `group: true`, and a row with `replaced: true` for each
  member the checkout's `bind` replaced. The home has `roles.json` with each role and
  member. These stop the compose with exit 2: a name in `provides` or `bind` for a group
  role, a list for a role no module declares `many`, `many` for a kind other than
  `agents`, one module declaring `one` for a role another declares `many`, a reference
  to a group in front matter, and a reference to a group with no member. See Let several
  modules add reviewers in `docs/harness.md`.
- An agent's frontmatter `paths` lists the files of a change it reads, as globs from the
  checkout root. `roles.json` contains the `paths` of each member of a group role. qory
  leaves the key and its whole value out of every agent file it writes for a runtime.
- The compose checks every agent's `paths`: a `paths` that is not a glob or a list of
  globs stops the compose with exit 2.
- A list in `bind` for a role that is not a group stops the compose with exit 2, where
  before qory refused it when it read `qory.yaml`.
- The harness in a workspace's settings in Qory Apiary can bind a group role to a list,
  as a checkout's `bind` can: a run from a run code composes the list as the group's
  members.
- A walled run whose read-write `--mount` or `wall.mounts` entry is your home folder or
  qory's state directory, or a folder that contains either, stops with exit 2 before
  anything starts, as `mount a narrower folder: the mount <path> is your home folder, and
  a walled run may change any file in a read-write mount`.
- A run from a run code given `--machine-steps-file <file>` records the start of its
  machine as its first step, `start machine`, of kind `machine`, with one line per entry
  of the file, such as `start Docker  3.2 s`. A machine's start script passes the flag,
  and `qory run --help` does not show it. With a bad file, such as one that is missing,
  the run has no such step, qory prints one line, and the run goes on. See The record in
  `docs/run-record.md`.
- A run whose model keys all reached their limit ends with `✗ the run stopped: usage
  limit` after the runtime's line, exit 1, as a cancelled run does. qory closes the run
  `paused` with the reason `model_key_limit` and the runtime's exit status, and Qory
  Apiary can continue the run. `qory run resend` says the end of such a run as `stopped:
  usage limit`. `qory apiary run list --state stopped` lists the runs Qory Apiary has as
  `paused`, and the list shows their state as `stopped`. See `docs/run.md`.
- A repository adds a step to a workflow of the stack it extends with a workflow hook
  under `harness.hooks` in its `qory.yaml`, and copies no workflow. A workflow hook is a
  `check` hook, a `review` hook or an `enrich` hook, which writes notes for the agents
  that start after it. The stack declares the hook points of each workflow under
  `workflows.<name>.hook_points` and allows workflow hooks with `extending.hooks`: 3 per
  point, 10 per workflow and 10 minutes per hook when it sets no other. A workflow hook at
  a point the stack does not declare, of a kind the point does not take, or over a limit
  fails the compose with exit 2. A hook's program is read from the commit at HEAD of the
  checkout, since the hook runner runs the file as committed in git: a program that is
  not committed, a link or a folder fails the compose with exit 2 too. The compose
  writes `hooks.json` into the home, with each program by its path in git from the
  checkout's root, and the workflows' files stay the same. See Add a step to a
  delivered workflow in `docs/harness.md`.
- A module's `roles` takes a contract for an agents role: `roles: {agents: {developer:
  {fill: one, contract: roles/developer.yaml}}}`. The contract lists the level-2 headings,
  the front-matter keys and the tools that an agent needs, and whether it needs a tier.
  The compose fails with exit 2 when an agent that fills the role lacks one of them, and
  lists each missing part. A group role takes a contract with `fill: many`, and the
  compose checks each member. A contract file that is missing or malformed fails the
  same way. See The role contract in `contracts/harness/v1/README.md`.
- `qory artifact push <type> --name <name> --withdraw` stores a version of `<type>/<name>`
  with no files and the mark withdrawn, in place of uploading files. A gate, a stage input
  and the work item's pages leave out a name whose newest version is withdrawn, and a later
  push of files lists it again. qory exits 4 with a fix line, before it sends the push, for
  a name with no version, for files given with `--withdraw`, for a name whose newest version
  is already a withdrawal, for a name whose newest version a person uploaded, and for a name
  whose newest version a member approved at a gate. A run cannot withdraw `questions`,
  `review-comments`, `verdict` or `proposal`, which Qory Apiary reads itself, or a type whose
  `artifact_types` entry in the process template has `withdrawable: false`. In a run, qory
  sends the push, Qory Apiary refuses it with 422, and qory exits 4 with that refusal.
  Outside a run, qory refuses those types itself and reads the template from the factory
  modules that the checkout exports. Outside a run, qory also records a withdrawal as a
  version folder with no files in `.qory/artifacts` and sends nothing; a refusal creates no
  folder, and the store has no approvals to check.
- An entry of `artifact_types` in a `process.yaml` may set `withdrawable` to `true` or
  `false`, for a standard type and a custom type. Without it, a run may withdraw a name of
  the type. Any other value fails with the file and the fix. `contracts/harness/v1/process.schema.json`
  has the key.
- A push check does not run for a withdrawal in a walled run: a push with `withdraw` true
  and no files passes the check, because it has no file to check. A push with `withdraw`
  true and files takes the same path as any push.
- A run from Qory Apiary, with a run code or a run key, adds the member `qory` to
  `inputs.json`: `{"harness_extensions": {…}}`, the harness report's `extensions`, `{}`
  for none. A run with a run key and no run code has no inputs, so its file has the member
  `qory` alone. A push check of such a run gets `--inputs <path>`, with a copy of the file
  that the run's user can read mounted read-only at that path. Inputs of a run code that
  already have a member `qory` stop the run before it opens, with exit 1: `remove the
  input qory: qory adds that member to inputs.json; the code is used`. Inputs that are not
  a JSON object stop it the same way: `ask Qory Apiary's instance admin: the run code's
  inputs are not a JSON object; the code is used`. See The run key from a run code in
  `docs/run-code.md`.
- A run from Qory Apiary also writes `inputs.json` into the composed home, so a hook of
  the harness reads the inputs at `$QORY_HARNESS_HOME/inputs.json`, with a run key as well
  as with a run code.
- Each run has a route from its session to `qory run`: a program in the session sends a
  plain HTTP request to `QORY_HOST_URL`, `http://host.qory.invalid`, through `HTTP_PROXY`.
  qory serves no path on it, and answers `404` to a request of the session that runs. The
  setup container of `wall.setup: outside` gets neither the variable nor the route. See The
  route to qory in `docs/run-checks.md`.
- A session runs the repository's full test suite when the run documents have `full_suite`
  true in `type_settings`. A session runs no suite when `full_suite` is false, when
  `type_settings` has no `full_suite`, when the documents have no `type_settings`, and when
  `full_suite` is outside `type_settings`.
  Forager's after step runs it after the agent's container is removed: the suite's command
  from the repository's `commands` runs in a fresh clone of HEAD, in a container of the
  run's image on the run's network, so the run's egress policy applies. A session whose HEAD
  is the commit that the run has a suite result for runs no suite, so a session that makes
  no commit runs the suite on HEAD once, when the run has no suite result for that commit.
  The limit is `command_limits_minutes.full_suite`, 60 minutes by default, as the after
  step's time limit.
  A suite that ran and failed posts `changes-requested` with one point over a `passed` verdict
  or none, or adds the point to an `escalate`, and does not end the run `failed`; when the
  proxy refused a host while the suite ran, the point has the host. A suite that did not start
  posts `escalate` with the point `The full suite did not start: <cause>.` A session whose
  after step did not run posts `escalate` with `The full suite did not run: ...`. A container
  that did not start posts the cause alone, `The full suite did not start, because its
  container ...`, with the macOS case named. qory prints the same cause as a line at the
  launch, and in fewer words as the line at the end of the run. A step that reaches its
  limit before the suite's command started posts `escalate`; one that reaches it after stays
  red. A green suite posts nothing. If qory cannot post the verdict, the run closes
  `failed`. A stop of `qory run` during the suite closes the run `cancelled`, with the
  reason `interrupted`. See The full suite in `docs/run-checks.md`.
- A run whose model key the model provider rejected, while a model key of the run is
  usable or waits for its renewal, ends with `✗ the run stopped: access refused` after
  the runtime's line, exit 1, or alone when the gateway closed the run. qory closes the
  run `paused` with the reason `model_key_switch` and the runtime's exit status, and
  Qory Apiary can continue the run on a usable key, or once the key is renewed.
  `qory run resend` says the end of such a run as `stopped: access refused`. A run whose
  model keys the model provider all rejected ends with `✗ the run failed: the model
  provider rejected every model key` after the runtime's line, exit 1, and qory closes it
  `failed` with the reason `model_key_unauthorized` and the runtime's exit status. See
  `docs/run.md`.
- Version 1 of the review report format, `contracts/harness/v1/review-report.schema.json`:
  the `report.json` that one reviewer of a review round writes. No qory command reads
  it. It has `reviewer`, the reviewer's agent name, and `findings`, each `blocking` or
  `non-blocking`, with `quote`, `problem`, `fix`, `proof` and `point`, a line with at
  least one character that is not a space. See The review report format in
  `contracts/harness/v1/README.md`.
- Version 1 of the primitives, `contracts/harness/v1/primitives.schema.json`: the `line`,
  `title`, `text`, `reference`, `link` and `amount` that the schemas of artifact types have in
  common. A `json_schema` in a `process.yaml` can refer to a definition by the address of
  the file, such as
  `https://qory.dev/contracts/harness/v1/primitives.schema.json#/$defs/title`. qory resolves
  that address from a built-in copy and reads no file or URL; a reference to any other
  address fails as before. See The primitives in `contracts/harness/v1/README.md`.
- An artifact type of a `process.yaml` can have `deliver: {send: end_of_run}` or
  `deliver: {send: after_gate}`. `deliver` marks a type that Apiary delivers to the
  target in the run documents, at the end of the run or after the gate of the run's
  stage passes; a type without `deliver` is stored and never delivered. Only a
  structured type has `deliver`, with a `size_limit` of at most 786432 bytes, and its
  `json_schema` has the root `type` `object`, so that no value but an object validates,
  and a top-level property `target` that is the primitive `reference`, written as a
  `$ref` to `primitives.schema.json#/$defs/reference`, in an `allOf`, or through a
  definition under `$defs`, or as a written-out copy of that definition. In a
  written-out copy, each definition that it refers to under `$defs` is the definition of
  that name in the primitives. The `target` has no `type` beside the reference but
  `object`, on the property or in an `allOf` entry. Its name is in the `required` list
  of the root, and only the root list counts. A schema fails when `$id`, `$anchor` or
  `$dynamicAnchor` is a key anywhere in it, also as the name of a property or a
  definition, because `$id` changes where a `$ref` points. It fails when the root
  `$schema` is anything other than `https://json-schema.org/draft/2020-12/schema`, with or
  without a final `#`, because draft-07 ignores the keys next to a `$ref`. It fails when
  the `$ref` that leads to the `target` goes through a `$defs` name with a character
  other than a letter, a digit, `_` or `-`, because the compiler decodes `%`, `~0` and
  `~1` and splits a name at `/`.
  A `deliver` that breaks a rule stops the command with the fix on the first line, at
  most 100 characters, and the type name on the second line, such as ``Add a top-level
  `target` of the primitive `reference` to the schema, or remove `deliver`.``
- A top-level property of a type with `deliver` can have the keyword `x-qory-fill` with
  one of these values, each on one property at most: `pushed-commits` on a list whose
  `items` are the primitive `reference` (the commits qory pushed to the target, oldest
  first), `pushed-head` and `pushed-base` on a `reference` that the property takes
  through a `$ref`, to the primitives or to a local `$defs` `reference`, with no `type`
  beside the `$ref` but `object`, `pushed-branch` and `pushed-base-branch` on a string,
  and `pushed-commits-left-out` on an integer. qory stops the command with the fix on
  the first line when `x-qory-fill` is on `target`, below the top level, on a property
  of another shape, a value that qory does not fill, or in a type without `deliver`.
- A stage of the `process` of a `process.yaml` can have `outputs`, a list of objects
  with `type`, the name of an entry of `artifact_types`, and `required`, `true` or
  `false`, `false` when left out. qory stops the command
  with the fix on the first line when a stage has an output type that `artifact_types`
  does not list, or when a stage lists a type twice; the message has the stage and the
  type.
- An output of a stage can also have `when` and `unless`, each a condition, and `check`,
  as the process schema of Qory Apiary defines them. `process.schema.json` checks their
  form, and qory checks no value of them. Any other key of an output stops the command
  with `Remove the unknown key from the entry of outputs.` and, on the next line, `... and
  an output has only type, required, when, unless and check.`
- A run whose work item has a stage round reads and posts the findings of the work item.
  The diff of a review join starts at the base that Qory Apiary stores for the run's target,
  else at the commit the run started at; qory fetches a stored base that the checkout lacks
  by its id, at depth 1. `qory.review_session.previous_findings` is the file of the findings
  that the group's reviewers raised in the rounds before, with their replies; it is left out
  when the work item has none. A session that writes gets `open-findings.json` in its inputs
  folder, the open findings of the work item and those that a person accepted, and once it
  has pushed, qory posts the replies of its newest `build-ledger` before the next-session
  request. Each event has the id of the work item's stage, such as `st_8w3k0q9t2v`.
- A review join ends with the findings of its round. qory reads the report of each expected
  reviewer from the reports folder, posts the raise, repeat and close events in batches of at
  most 100 events and 8 MiB, and sends the verdict: `passed` when the answer lists no open
  blocking finding of the stage, `changes-requested` otherwise. When a session records `changes-requested`
  or `escalate`, qory posts the events and sends no verdict; when it records a verdict and
  leaves no report, qory posts nothing. A `report-<role>` finding of a reviewer that no file
  of the change needs is closed as fixed, only when the work item has a base for the target
  and the changed files were read in full.
- A review session may record `passed` when the last verdict of the same workflow is
  `passed`, in the current stage, on the commit that the session reviews. qory then sends
  the verdict of the round too.
- The full suite raises or repeats the check finding `suite` when it is red, does not start or
  is stopped, and closes it when it is green, where qory posts the verdict of the suite.
- On a Mac whose disk ignores letter case, qory keeps the step copies of a Verify session on
  a case-sensitive disk image, `~/Library/Caches/qory/step-volume.sparsebundle`, so the steps
  run instead of stopping. If qory cannot make the image, each step stops as before, and the
  last line of the stop has the cause.
- The compose report has `exclude_lines`: the lines that the compose keeps in the
  checkout's `.git/info/exclude`, each as written there and sorted: `/.qory` and one line
  for each link that stands in the checkout, such as `/.claude/agents`. The list is `[]`
  when the compose keeps no line there, as for a home outside the checkout. The worktrees
  of a repository share one exclude file, and the list has only the lines of this
  checkout's compose. A tool that checks `.git/info/exclude` can accept these lines. After
  `qory harness remove --runtime`, the list keeps only the lines whose link still stands.
- `dev.qory.run.started` and `dev.qory.run.registered` have `qory_version`, the version
  that `qory version` shows.
- The line of the setup step `prepare` says how many files the image's copy added, their
  size and the time it took: `qory run prepare: 1,204 files, 38 MB, 44.4s`.
- Each review session's `qory.review_session.outputs` has the stage's declared outputs
  whose type has a `json_schema`, keyed by type and inline.
- A push check's container has `QORY_SESSION_WORKFLOW`, the workflow of the session that
  runs as the push arrives; a check while no session runs has none.
- A workflow entry of a stack takes `reviewers`, the agents that review its work, in place
  of `review_group`: `workflows: {propose-changes: {reviewers: [proposal-reviewer]}}`. A
  name may be a role that one agent fills. The compose stops for a name that is no agent of
  the harness, and `qory run` does nothing with the list.

### Changed

- The check before a push looks for the lines of a stored secret of several lines.
- A wrong value for an option now gets a plain error, such as `must be a duration like "30s"
  or "5m"` for `--timeout`.
- When `take` gets the work item in Claude Code or Codex and then fails, the agent also
  tells you: `Work item 12 is still yours: take it again, or hand it back.`
- `take` on a closed work item says `Nothing is left to do: this work item is closed.` Before,
  it told you to take another one.
- When the harness's hooks need Node and your computer has none, qory tells you to install it
  and put `node` on your `PATH`. Before, it showed only the error of the search.
- The installs of a step manifest run once in each pass, and each step starts from a fresh
  copy of what they left. Before, they ran again before each step.
- `docs/run.md` is split into pages by topic, so that GitHub shows it with working section
  links. It starts with `qory run`, the hello example, the wall and the images, and links
  each section that moved.
- `qory run` runs the full suite and the hooks at a session's end on the commit that it
  pushes: after it committed what the agent left and merged the base, and before the push.
  Before, they ran before that commit and that merge, so a merge that breaks the suite was
  pushed with no test. A session with no commit whose merge brings the base in runs the
  suite on the merge. When the merge has conflicts, the suite runs on the session's commit.
  The suite is a step of kind `after` outside the session. A review no longer stops because
  the agent of a session with a suite left changes uncommitted.
- `qory run` no longer pushes its merge of the base by itself in a run that writes. The merge
  goes out with the next tested push, and the next-session request has `base` and
  `base_version` from then on. In a run whose sessions push nothing, qory runs the project's
  test command on the merge before the first session, also with `full_suite` false. When the
  tests fail, it pushes nothing, starts no session and returns the work item with the verdict
  `changes-requested`. Before, qory pushed each of these merges with no test.
- `qory run` merges the commits that a person pushed to a change request during a session before
  the full suite and the hooks run. Before, it merged them at the push, after the tests.
- A run from a run code with the workflow `hello` of `examples/hello` works on Codex as on
  Claude Code. It starts the skill `workflow-hello`; the command `/hello` is for a person at
  a terminal.
- Qory Apiary builds a project's image again once a week, and after an update of qory that
  has new images. Each build upgrades all packages of the image, also those of its base
  image. Before, it upgraded only the packages that Qory adds, such as ffmpeg.
- The images `agent`, `agent-docker` and `prebuild` have Debian's packages of the Monday of
  the week in which they are published, instead of those of 2026-09-18. So do the packages
  of the Node image they start from. Chromium goes from 153.0.8010.47 to 156.0.8078.159 or
  later.
- The `agent-docker` image has Docker 29.10.2 instead of 29.8.1.
- A run whose runtime's program, such as Claude Code or Codex, cannot be installed closes
  `failed` with `runtime_install_failed`, also when the pinned version does not exist.
  Before, it closed with `no_session`. The printed lines and the exit status are the same.
- The step that composes the harness is named `compose the harness and install Claude Code`,
  or `… install Codex`, when it installs the runtime. It is `compose the harness` when it
  installs none, or when you name no runtime. Before, it was named `compose the harness for
  claude`.
- `qory access-key enrol` no longer prints the line `stored secrets: yes` or
  `stored secrets: no`.
- When a locked check or a demo scenario fails before Verify's first session, the work item
  now returns to Build at once, with a finding for each failure. No session starts. Before,
  every session of Verify ran first. The workflow's entry in `process.yaml` needs a
  `return`: without one, the sessions start as before, and the review after them returns the
  work item. See The steps before the session in `docs/run-checks.md`.
- The result file of a step with `harness: true` may have `failed_scenarios`, the demo
  scenarios whose script failed. See The step manifest in `contracts/harness/v1/README.md`.
- A demo that fails again for another cause gets a new finding with that cause. Before, the
  open finding kept the earlier one.
- Each finding in `open-findings.json` and `previous_findings` has `answered`: true when the
  finding has a reply after it was last raised, repeated or reopened. A return before
  Verify's first session closes no finding of a demo or a criterion, so `answered` tells a
  repaired one from one that failed again.
- In a stack with a `review_group`, a skill or a command may set `license`, `version` and
  `compatibility`. One refusal has every skill, command and agent of a module whose
  frontmatter the stack does not take, with the `exclude` that leaves them out.
- When a module that `qory.yaml` adds has an entry of the stack it extends, the example
  excludes the added module's entry, not the stack's, also when the stack lists its module
  by a path or a git source alone.
- A harness with hooks does not compose into a folder whose path has `"`, `$` or a backtick.
  Before, a shell ran `$(id)` in such a path at the next hook. Move or rename the folder.
- A walled run of Claude Code also removes the image's values of `GIT_SSL_CAINFO`,
  `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE` and `AWS_CA_BUNDLE`, and of the variables that
  `wall.ca_env` and `wall.ca_trust` list. The values the wall sets stay. Before, the image's
  value stayed in a run with no credential and no path rules, and in any run whose
  `wall.ca_env` leaves the variable out. If your image names a private authority only
  through such a variable, add the authority to the image's system store, such as
  `/etc/ssl/certs/ca-certificates.crt`, and to the file the program reads by default when
  that is another one, such as `certifi`'s for Python's `requests`. `wall.ca_trust` does not
  replace this: it adds the run's certificate, not an authority of the image.
- A module that sets `BASH_MAX_TIMEOUT_MS`, in its Claude Code settings or its `env`,
  fails the compose: Claude Code's runtime descriptor sets the shell-call cap. Remove the
  variable from the module.
- `qory run` installs a runtime from the `install` block of its Forager descriptor: the npm
  package and dist-tag, each platform's package and version suffix, and where the program
  is in the tarball. qory names no runtime in its code, so a runtime with the block
  installs with no change to qory. Claude Code and Codex install from the same packages
  as before.
- qory reads each runtime's folders and variables from Forager's runtime descriptors, not
  from names fixed in qory's code. A walled run of Claude Code removes the image's values
  of the variables with its descriptor's `env_prefixes` and of the ones its
  `secrets.denies` lists, and stops on an image with a folder of its `system_config`. A
  run's build checks the image for the run's runtime the same way, also an environment
  image it starts from that an earlier run built. A walled Codex run binds its hooks'
  folder at each folder of Codex's `system_config`, and stops when the descriptor lists
  none. A review's reports folder may have no part that is one of the review runtime's
  `protected_folders`, `.codex` on Codex.
- `qory run pool` checks the cloud metadata service with qory's Linux build, the runs'
  helper, mounted into the container of `wall.image`, in place of node. A pool whose
  `wall.image` has no node, such as `python:3.13-slim`, claims runs.
- `qory image check` checks that the `cli` of each forge in
  `contracts/harness/v1/forges.json` runs in the image, and notes a missing one, where it
  failed an image without `gh`: `no gh on the image's PATH, <PATH>`.
- A walled read run on Codex gets `rules/read-access.rules` from qory: a rule that allows
  each `qory` command a read run uses, and one that forbids each command of the modules'
  `read_denied_commands`. A read run on Claude Code gets Bash deny rules for those
  commands. `read_denied_commands` is a new optional key of `qory-module.yaml`: a list of
  commands, each a list of words, such as `[git, push]`. See
  `contracts/harness/v1/README.md`.
- A compose for claude also refuses `ANTHROPIC_DEFAULT_MODEL`,
  `ANTHROPIC_SMALL_FAST_MODEL`, `CLAUDE_CODE_AUTO_MODE_MODEL` and `CLAUDE_CODE_EXTRA_BODY`,
  in the same places as the other model variables. qory takes the list from
  `model.overrides` of each runtime's Forager descriptor.
- Over the agent's `escalate`, qory adds no point for a red full suite or a red hook: the
  escalate stands, since the next run runs them again. A suite that did not start or run,
  with a cause the agent cannot fix, gets no verdict under any verdict of the agent: it ends
  the run `harness_invalid` as a fault file of the harness does, with the suite's line as the
  reason. A suite whose command wrote its status file, or that reached its limit before its
  command, counts as a red suite.
- The point of a red full suite in a run from Qory Apiary has no fix
  `Refused connections: the run's Connections tab, Denied.`: qory sees no refusals there.
- The gateway's 502 refusal code, which qory prints when a call to Qory Apiary gets no
  valid answer, is `apiary_unavailable`.
- In the error for a git source that is not https, the cause line starts with
  `A run from Qory Apiary`.
- When Qory Apiary does not accept a diagnostics key, or `qory apiary enrol` finds one
  stored or cannot finish its enrolment, the fix names the diagnostics key's files in the
  server's directory, in place of the whole directory, so a member key there stays.
- A walled Codex run with no run code that gets its run configuration from Qory Apiary, as a
  run given a run key, a run through `gateway.server.via` and a run on a machine with an
  access key do, goes on in a new session on another model key, as a run from a run code
  does. The new session keeps the harness that session 1 composed and works in the same
  folder. The git session of a run that works in a copy runs once, after the last session,
  and the work of every session comes back then. A run that ends between two such sessions
  keeps its copy.
- A walled Codex run from a run code, with or without `shared_run`, goes on in a new session
  when the gateway stops a session at a model key's limit or after the model provider
  rejected the key. The gateway picks the new session's key as it joins. The new session runs
  the same workflow with the same inputs, a new Codex home and what is left of the time
  limit; the conversation starts again. The run closes `paused` when a key that stopped a
  session of the run stops one again, or when the run's record does not have the session's
  model key name. A run without a wall closes `paused` as before.
- The session that writes the locked checks may no longer run `git stash push
  --include-untracked -- ':/' ':!/.qory'`, in the checkout or in a change request folder.
  Run `git stash push --include-untracked -- ':/' ':!/[.]qory/*'`, which the harness
  writes.
- A red full suite and a red required hook raise findings of the work item, and qory sends
  the verdict from its open blocking findings, with no points. In a session whose workflow
  has `judges: false`, they raise their findings, and qory sends no verdict, except over
  `escalate`. The hooks of a review join raise their findings, and the round sends the
  verdict, unless an agent hook of the join could not join. Verify's findings of a
  criterion are by `locked-checks`, and of a scenario by `demo-evidence`.
- An agent hook's session gets the hook's earlier findings of the stage in
  `qory.hook_session.previous_findings`, in the form of `qory.review_session.previous_findings`.
  The report of a required agent hook raises, repeats and closes the hook's findings, blocking
  and non-blocking, by `hook-<index>`, as a reviewer's report does. When the hook did not
  run, wrote no report or wrote one not in the review form, qory raises a blocking finding
  by `hook-<index>-run`, which the hook's agent does not get; the hook's next valid report
  closes it.
- Before the next-session request, a walled run proves that the session's agent stopped, and
  a write run removes the setup container, also after a session that keeps no work. A
  failed proof or removal closes the run `failed` before the request.
- A run of a work item works on the branch in the documents' `write_place.ref`, in place of
  `qory/<work item id>`.
- The report of a push lists each place that it moved with its `collection` and
  `write_path`.
- `qory run prepare` copies the image's copy of the repository with one worker per CPU.
- A session that makes no commit runs no full suite: the after step skips the suite when
  HEAD is the session's start commit, in each folder, and qory prints `the full suite did
  not run: HEAD has no new commit`. The start commit is HEAD before qory's merges of the base
  and its commit of what the agent left, so a session that starts at such a commit runs the
  suite on it. A review join with no suite result for the pushed commit, when that commit is
  the start commit, starts with no `suite_result`. See docs/run-checks.md, §The full suite.
- A process with no `round_limit` starts at most 2 times on one work item before a member
  is asked, down from 3.
- Each entry of `qory.change_requests` in `inputs.json` has `harness_extensions`: the
  `harness.extensions` of the folder's `qory.yaml` at its start commit, `{}` for none, and
  the top-level value for `.`. A folder's file that does not pass qory's checks stops the
  run before session 1.
- The scope check before a push gets `--folder <name>` for the folder of a change request
  other than `.`, so that the check compares the folder's commits with the plan's files of
  that folder. A scope check that does not take `--folder` stops the push with
  `harness_invalid`.
- The clone that a push check of a lock type gets has the folder of each change request
  other than `.` at the session's head, no longer at its start, so a lock can list a file
  that the session committed in that folder. The session that writes the locked checks may
  end its step, and run `scope`, `freeze` and `run targeted`, with `--folder <name>`, and
  run `git status`, `git diff`, the stash and the reset in that folder.
- Each workflow of a stack needs a `name`, in a `qory-stack.yaml` and in the harness section
  of a `qory.yaml`: the text a person reads for it, one line of 1 to 60 characters. No two
  workflows of a stack have the same name, in any case and with spaces joined. A stack whose
  workflow has none stops with `Add workflows.<id>.name, at most 60 characters.`
- A push check's working folder also has the approved version of each artifact of the
  type and of each `reads` type, under `<type>/<name>/v<N>/`, when a newer version exists.
  An approved version that is a withdrawal or that a cancelled run wrote is left out.
- In every run where qory checks what a session sends to Qory Apiary, a session that
  judges gets a refusal for a POST to `/verdict` or `/artifacts` that cannot be read in one
  way, such as one with a member twice, as the other sessions do. Line 1 for a verdict is
  `Send the verdict as one JSON object, with each member once in lower case.`
- In `process.schema.json`, the description of the condition `feedback: new` has the return
  of a run of the stage itself beside the return of a run of a later stage. No rule changed.
- In a run with no run code, a line of `qory run` about one change request has the word
  of its integration, such as `Pull request: <address>`: the line with the address, the
  lines of the submit program, and the line for commits that qory could not list. The
  integration is the one in `forager.yaml` whose credential `hosts` contain the host and
  whose `change_nouns` has a word for the kind. Without such an integration the word is
  `change request`, as in `Change request: <address>`. The two review stops about a
  version, `qory worktree add --pr`, the `worktree.pr` refusal and the comment that
  `qory setup repo` writes say `change request`. The lines of a run with no run code
  that pushed nothing no longer say that qory opened no pull request, and a line of the
  submit program no longer ends with `Pull request of the repository: <reason>.`
- `forager_version` in `dev.qory.run.started`, in `dev.qory.run.registered` and in the user
  agent of Forager's requests is the version of Forager that qory is built with, or `dev`
  for a build that replaces Forager. It was qory's version.
- The machine step lasts as long as the machine took to start: it starts when the earliest
  entry of `--machine-steps-file` started, with `started_at`, and ends when the latest
  ended. When Forager refuses a time, such as one ahead of this machine's clock, the step
  starts or ends when qory writes it. It showed 0 ms.
- A run on a work branch that starts on another commit of the branch shows that commit in
  the fetch line, then the target version: `qory run: fetched example-org/shop at
  7aa0a0103d7f, base 0d62793fbf11, in 3.2s`. The line showed the target version alone. The
  fetch step's name has the branch and no commit: `fetch github.com/example-org/shop at
  qory/wi_x`.
- qory pins Forager main ee18255b. The record has `dev.qory.run.egress_ended` for each
  connection that the run's proxy allowed, and one `dev.qory.runtime.tool_denied` for each
  tool call of Claude Code that was denied, right after its `dev.qory.runtime.tool_result`.
- Every qory command that describes an integration, such as `qory run`, `qory gateway`
  and `qory config`, refuses a description whose `source` role lists one kind in two items
  of `event_kinds`, as the integration contract does. The refusal names the item to
  remove.
- The lines of a local run's submit step say "pull request" where they said "draft", as a
  forge without drafts opens a ready pull request: `Pull request: <address>` in place of
  `Draft: <address>`, and "opened no pull request" in place of "opened no draft".
- A run whose build of its target's image fails now closes with a reason that names the
  failed side, in place of `prebuild_failed`, so Qory Apiary can tell the repository's
  part from Qory's. `build_config_missing` is a target with no development container
  configuration. `build_config_refused` is a configuration that asks for what the build
  does not take, such as `dockerComposeFile`. `build_commands_failed` is a failed `RUN`
  step or lifecycle command, a `COPY` of a file the repository does not have, or a pull
  of a base image or feature that its registry does not have or denies.
  `build_platform_failed` is Qory's side, such as the push, the gateway, an unreachable
  registry or a denied pull of a standard image, `<pool.registry>/shared/<name>`, and any
  failure qory cannot place. qory takes only these causes from the build's result and
  ends any other with `build_platform_failed`, as it does `environment_image_missing` or
  `prebuilt_image_too_large` that the run's documents do not back. A fetch for the build
  that fails, also when the run's host proxy does not open, closes the run with
  `target_fetch_failed`, and a target with no repository on the run's host with
  `build_platform_failed`, where both closed with no reason before. See "The build of the
  target's image" in docs/run-target-image.md.
- A copy of a module in the home leaves out each folder below the module's top that
  contains a `qory-module.yaml`, and those files no longer count against the limit of
  10,000 entries. Such a folder is another module. A stack composes that module when
  the stack selects that module by its name, or by a source whose `path` is the folder.
- Every Build run sends the base of its target to Qory Apiary, also when a step has no
  finding to post: the base then goes alone, with `"events": []`. The base is
  `qory.branch_base`, the commit where the work branch was cut. Until this change, a run
  sent a base only beside a finding, and only when it started with no version and no
  pushed commit of the target, so a clean first round, or the first run of a second take
  in, stored no base. A run sends the base once, and none when the findings list the same
  base. A 409 `base_changed` no longer stops the run: the run prints `qory run: Qory
  Apiary did not store <short commit>, where this run's branch was cut, because this take
  in already has a different base commit. No action is needed.` and sends the findings
  again without the base. See "The findings of a run" in docs/run-reviews.md.
- A review join in a Build run and the review after Verify diff from the newer of two
  commits: the base that Qory Apiary stores and `qory.branch_base` of the run. When the
  stored base is not in the history of the reviewed commit, or neither commit is in the
  history of the other, the diff starts at `qory.branch_base`. A stored base older than
  the branch's cut, after a cancelled run and a move of the default branch, or after a
  merge of the target into the branch, no longer puts commits of the default branch in the
  diff. A failed read of the history stops the run with `qory could not read the history
  between the two base commits, so the review did not start`. See "A review after Verify" in
  docs/run-reviews.md.
- The run snapshot's work item may have `take_in`: `{"number": <n>}`; qory decodes it.
- A module's `env` in `qory-module.yaml` may set a variable to an absolute path outside
  the module, such as `npm_config_store_dir: /tmp/pnpm-store`. The launch, the set-up and
  the session get the path cleaned, never joined to the module's folder. Until this
  change, the compose refused any value that was not a path inside the module. A value
  that leaves the module, such as `../other`, fails with `Set env.<name> to a path inside
  the module or an absolute path.` A name fails with `Remove env.<name> from the
  manifest.`, whatever the value, when it is on Forager's deny list, such as `PATH`,
  `HOME`, `NODE_OPTIONS` or a `QORY_` name, starts with `LD_`, or is `NODE_PATH`,
  `BASH_ENV` or `ENV`, in any case. Until this change, the compose refused only
  `QORY_HARNESS_HOME` of these.
- `previous_findings`, the file of the findings that a review session reads, has the
  findings that a person closed, each with `"closed_by": "person"` and the `state`
  `accepted` or `dismissed`. The file left them out until this change, so a reviewer could
  raise the same problem again as a new finding. A report that repeats such a finding
  leaves it closed.
  When `previous_findings` would be over 64 MiB, the stop has the cause alone, since closing
  findings no longer makes that file smaller. For `open-findings.json`, line 1 stays `Close
  findings of the work item in Qory Apiary, then start the stage again`.
- `qory run pool` accepts a claim whose `max_lifetime_minutes` is up to 10080 (7 days), up
  from 1470.
- `qory image check`, and the `Check tools` step of a write run in a copy, need git 2.32 or
  later, up from 2.25. Git 2.32 is the first that reads `GIT_CONFIG_GLOBAL`, which the git
  session of a walled run and the full suite's after step set to `/dev/null`; an older git
  reads the agent's `~/.gitconfig` there.
- When the full suite's after step exits 71 (the clone of HEAD failed) or 72 (git could not
  read HEAD), it prints the first 20 lines of git's error to standard error after its line,
  so the suite's output shows why git failed. The script sent git's error to `/dev/null`.
  None of it goes to standard output, so a `qory-suite-head` line in it does not count.
- In a walled run, only a variable of the server, `--env` or `wall.env` whose name starts
  with `AGENT_`, in exact case, reaches the agent's container, with the prefix removed once.
  Every other one reaches only the setup container, unless Forager's deny list lists it:
  then it reaches no container. `AGENT_X` reaches the setup container
  as `X` too, unless `X` is set. A setup with `wall.setup: inside` gets only the agent's
  variables. Forager's names and the harness's values keep their names. Before a walled run
  starts, qory refuses such an `--env` name, and it refuses such a `wall.env` name as it
  reads `forager.yaml`: one that is `AGENT_` alone, whose rest is not a variable's name, or
  whose rest is Forager's or on Forager's deny list in any case, such as `AGENT_PATH`,
  `AGENT_QORY_RUN_KEY` or `AGENT_GH_TOKEN`. Rename a variable to `AGENT_<name>` for the
  agent. For a value of `--env` or `wall.env` whose name has no `AGENT_`, `qory run`
  prints once per name: `qory run: use AGENT_DEPLOY_TARGET in --env: the agent
  gets only AGENT_ names`. A forge token or a model key passed without `AGENT_`, such as
  `GH_TOKEN`, gets the line `qory run: remove GH_TOKEN from --env: the gateway gives the
  agent its forge token` at each session when no setup container gets it; from `wall.env`,
  the line says which entry to remove. The refusal of `AGENT_GH_TOKEN` gives the same
  reason, and the refusal of a name whose rest is not a variable's name quotes the name.
  The line of an `--env` value that is not used has the name as `--env` gives it, such as
  `AGENT_LOG_LEVEL`. When the `AGENT_` name would not bring an `--env` value in either,
  the line says why in place of the notice, for every deny list, the runtime's included:
  `qory run: CLAUDE_CONFIG_DIR from --env is not used: the agent's runtime sets it, so a
  run never takes it from --env` for Claude Code, and from `wall.env` such a name gets
  no line. A name on Forager's deny list keeps `no source may set it`. `CODEX_HOME` from
  `--env` on Codex now gets the runtime's line in place of `the harness sets it`, as
  Codex's list denies it. A model endpoint variable, such as `ANTHROPIC_BASE_URL` or
  `AGENT_ANTHROPIC_BASE_URL`, gets `the run has no model key for its host. Add a model key
  for that host in Qory Apiary, or leave ANTHROPIC_BASE_URL out`, with `under
  gateway.credentials in forager.yaml` in place of `in Qory Apiary` for a run not from Qory
  Apiary, or `its value must be an https URL with a host, an optional port and no
  user name`. A value left out
  for another reason gets the line without a reason, such as `qory run: AGENT_LOG_LEVEL
  from --env is not used`. A name `X` that the same source also passes as `AGENT_X` gets
  no line; an unused value of `AGENT_X` from `--env` gets its line. The help of
  `--env` says that in a walled run the agent gets only `AGENT_<name>`, as `<name>`.
- A session reads the version that a gate approved, not the newest, for a plan type that
  the work item's stage does not write.
- A session may not set a member that qory fills at the push, the members that a type's
  schema marks with `x-qory-fill`, such as `base` of a `pull-request` version. In a walled
  run through a gateway that sends the run API address, a `qory artifact push` of such a
  type that sets one gets 422 `push_check_failed` with `Remove <member> from the <type>
  output: qory fills it at the push.`, the line that the outbox has. It applies in every
  such run, with or without push checks or a limit on verdicts, and a harness whose types
  mark such a member turns the run API check on before session 1. The outbox of a session
  is not checked this way: qory fills the members when it stores it. A review that reads
  `pushed-base` of a run's version reads the base that qory filled.
- A reply to a finding comes from the newest `build-ledger` version of the stage that
  this run wrote. A version that another run or a person wrote is not read for a reply.
  The ledger is cumulative, so qory posts only the rows of a pass above the highest pass
  of the same step in the newest ledger of any writer when the session started: a
  session that does not run `fix:f<n>` again posts no reply to `f<n>`. When that highest
  pass is above each pass of this run's ledger for an open finding that has a reply there,
  qory prints `qory run: <n> replies of the build ledger are not posted: an earlier ledger
  has a higher pass` (`qory run: 1 reply of the build ledger is not posted: an earlier
  ledger has a higher pass` for one) and posts none of them.
- A newest `build-ledger` of the stage that another run or a person wrote and qory cannot
  read no longer stops each later session that writes. It stopped the run before the
  session. qory skips a withdrawn newest build-ledger version, so it reads the version
  before it. qory cannot read a ledger that is not JSON in the form of the ledger, that
  has two files or a file over 4 MiB or a bad file name, or that has a row with a pass
  below 0 or above 100, since the harness writes 1 to 100. The session now starts, qory
  prints the line `qory run: this session posts no replies: build ledger version <n> fails
  qory's checks`, with the ledger's version number, and a second line, `qory run: ` with
  the first check that the ledger fails, in the words of that check's error, and posts no
  reply after it. Both lines also go to the status descriptor. A ledger that this run
  wrote and qory cannot read, and a ledger that cannot be fetched, still stop the run.
- A findings base is for one target, a collection and an address. qory compares both, so
  in a work item with two repositories of one collection, the base of one repository is
  no longer the base of the other, and each repository gets its base.
- A review report is invalid when it has more than 100 findings or more than 100 closes,
  or an `id` twice in its findings or twice in its closes. An invalid report counts
  as no report. The limits are in the review report
  schema and in `contracts/harness/v1/README.md`.
- qory masks the point, the problem, the fix, the proof, the reason and the place of each
  event of the findings that it posts, with the masker that it uses for the text that it
  prints. The reports and the build ledger are files that the agent wrote, and the run's
  masker has not seen them. qory masks a cause that quotes such a file before it cuts the
  cause, so a secret across the cut leaves no part of it in the posted text. The cause
  of a value that breaks a pattern of the report format shows `<value>`; it showed
  `the value`.
- When a stop of `qory run` cuts a red full suite, qory posts the finding `suite` after
  the red verdict, with 5 seconds for its GET and its POST. It shared the 5 seconds of the
  verdict before, so a slow post could leave the verdict without time.
- A GET that lists 500 findings, the most it lists, stops the run, where the work item
  may have more findings:
  `The GET of the findings lists 500, its limit, so <what qory did not do>` on line 1.
  This covers the read of the findings at the start, the replies,
  the finding of the suite, the round of a review, a post with no
  events and the GET after a post whose response was lost. qory stops before it writes
  `open-findings.json` or `previous_findings`, decides to repeat or close a finding,
  posts, or sends a verdict.
- When the GET that follows a post of findings whose response was lost lists 500, line 1
  of the stop is `Findings batch <k> of <n> is stored, so <what qory did not do>`, and
  line 2 is
  `The GET of the findings lists 500, its limit, and the work item may have more findings`.
  It was the line that a GET of 500 findings has elsewhere, which did not say that the
  batch is stored.
- The errors of the findings calls, of the replies and of the post of the suite put the
  cause on line 1, ending with what qory did not do, and the detail on the next line, as
  the stops of a review session do. Line 1 has at most 100 characters with `qory run: `.
- The help of `qory artifact push --decision` lists the notes that a decision can answer:
  a request for changes, a move, an escalation or an answer.
- The frontmatter `name` of each agent file for Claude Code must be the name of its entry,
  or be missing, in which case qory writes the file with the name added and no longer
  links it to the module. Claude Code registers an agent by that name, so another name
  could replace another agent. A name that differs stops the build with exit 1 and
  `Set name to <name> in the agent <path>, or rename the file, then run again` on line 1.
  An agent whose frontmatter does not parse stops the build too.
  So does an agent whose line 1 is `---` followed by spaces, tabs or any other character
  that JavaScript's `\s` matches, such as a no-break space or a form feed, with `Remove
  the spaces after --- on line 1 of the agent <path>, then run again`: Claude Code reads
  the frontmatter after that line, and qory reads none.
  Three more stops keep Claude Code and qory on one frontmatter for every agent, with the
  fix on line 1: a line 1 that starts with `---` and has more on it than an `\r` stops
  with `Write --- alone on line 1 of the agent <path>, then run again`; a `---` between
  the fences of the frontmatter or in its `name` with `Remove the --- from the
  frontmatter of the agent <path>, then run again`; and an entry name with a `---` with
  `Rename the agent <path> to a name with no ---, then run again`. A file whose line 1
  does not start with `---` has no frontmatter for either, and a line 1 of `---` with
  CRLF line ends reads the same in both.
  Three further stops keep every YAML reader on the entry's name. qory checks the text of
  the frontmatter, line by line, so the stops do not depend on a YAML reader. A `<<`
  anywhere in the frontmatter, which a reader may read as a merge key, stops with `Remove
  the << from the frontmatter of the agent <path>, then run again`. A line with the key
  `name`, bare or in quotes, at any indent, whose value is not the entry's name once a
  comment, the spaces and one pair of quotes are removed, stops with `Set line <n> to
  name: <name>, or remove it, in the agent <path>, then run again`. A `name` that qory
  reads, but that is not on exactly one such line at the start of a line, stops with
  `Write name: <name> once, not indented, in the agent <path>, then run again`.
  The checks of a reviewer run before these stops, so a reviewer whose line 1 is not
  exactly `---`, or whose frontmatter or entry name has a `---`, or whose frontmatter has
  a merge key `<<`, gets `Fix the frontmatter of the reviewer agent <path>, then run
  again` in place of the line of every agent. The stops for spaces after `---` on line 1,
  for a `<<` in a value and for the `name` lines apply to reviewers with their line, with
  `reviewer agent` in place of `agent`. A line in the body, after the closing fence, stops
  nothing.
  A frontmatter of more than 64 KiB stops the compose before qory parses it, on every
  runtime and for a reviewer too, with `Shorten the frontmatter of the agent <path> to
  64 KiB or less, then run again` on line 1: the time of the parse grows with the square
  of the number of keys. A skill's `SKILL.md` has the same cap, with `skill` in place of
  `agent`.
- The stops of a run from a run code that cannot start as a read run or a write run show
  the cause alone, as the stops of a review session do: line 1 is the cause and ends with
  `so the run did not start` (`so the session did not start` for a setup container that
  stays), and the detail follows on a line indented by two spaces. When line 1 has more
  than 100 characters after `qory run: `, `so …` moves to line 2 and the detail is line
  3. The text ends with `; the code is used`. The stops are a read run or a write run
  with no wall, a read run with `wall.setup: inside`, a read run whose setup container
  stays, a read-write mount in a read run or a review
  join, a checkout or working folder of a read run that overlaps qory's cache folder or
  the harness report, and a read run at the home folder. The text has no fix, and no
  reason code in parentheses: the reason stays the close reason of the run. A run you
  start yourself, with no run code, shows the fix first for a read-write mount, as
  before.
- A run from a run code takes its repositories from its documents, and no longer from
  `QORY_RUN_REPOSITORIES`: the repository of `target` goes into the working folder, and
  the repository of each entry of `read_targets` under `.qory/repositories`. The push step
  checks, commits and pushes the target alone, and the version it stores has no entry of a
  read target. For a read target with commits past its start, the step prints `qory run:
  The commits in a read-only repository were not kept: a run changes only its target.`,
  then `The repository is <path>.` indented by two spaces, once in the run. A read target
  with no address is not fetched, and the run goes on. A repository listed twice is
  fetched once. A read target on another host, of another owner on github.com, or inside
  another, stops the run before any fetch. A run with no `QORY_RUN_SYSTEM` fetches no read
  target. Documents with read targets and no target fetch each read target and push
  nothing. A read target for which the version of the work item's branch lists a commit is
  fetched at that commit. The fetch line and the fetch step say `and 1 read-only
  repository` in place of `and 1 further repository`. The setup container's
  `QORY_RUN_REPOSITORIES` is the target, then the read targets, and `qory run prepare`
  takes such a list up to 4220 bytes, a target and 20 read targets of 200 characters; a
  list that a run configuration sets stays at 256 bytes. The build of the target's image
  fetches the target's repository alone. The stops for a target that `QORY_RUN_REPOSITORIES`
  lists after another repository, or does not list, are gone.
- `qory destination clone` checks `destinations` against the explore contract's schema,
  `inputs.schema.json`, and reads each entry as the contract's destination. It also stops
  on a `{` or `}` in a path and on U+0000 in a collection. Line 2 of the error has the
  entry and the place in it that does not match the schema, such as `entry 1 does not
  match the schema of a destination at /id`.
- `qory destination clone` states the cause on line 1 of a failure that a member cannot fix
  in the session, such as `qory destination clone: The machine cannot store <id>, so nothing
  was cloned.`, in place of a line that starts with `Ask the instance admin of Qory Apiary`.
- An artifact type and an artifact name start with a letter: the rule is
  `^[a-z][a-z0-9]*(-[a-z0-9]+)*$`, at most 64 bytes. A name that starts with a digit, such as `1abc`, fails each check of a type or a name: in `process.yaml`,
  in `push_checks` and `scope_checks` of a module, in `plan` of a workflow, in `qory
  artifact`, and in the output types of a stage at the start of a run. The contract
  schemas and the messages state the rule. The message of `qory artifact` has the rule on
  line 1, `Set type to lowercase letters, digits and single hyphens, a letter first and
  no hyphen last.`, and `It has 1 to 64 characters. The value is <value>.` on line 2.
- A read run whose documents contain a harness document and whose inputs list
  `destinations`, such as an Explore run, fetches nothing before its session; the agent
  clones the destinations it needs with `qory destination clone`. A run with no
  `destinations`, such as Build or Verify, and a run that may write, which also reads its
  branch and runs its push step, fetch as before. A read run with `destinations` whose
  documents contain no harness document fetches its target alone, for the harness of the
  target's repository.
- On Claude Code, a read workflow's run allows `Bash(/qory/qory destination *)` and
  `Read(//tmp/qory-destinations/**)`, adds `/tmp/qory-destinations` to
  `permissions.additionalDirectories`, and gets that folder, new and empty with mode 700,
  before the agent starts.
- qory reads the run documents, the pool's answers from Qory Apiary, the answer to the
  next-session request, an integration's description and Forager's `runtimes.json` without
  a member that their contract does not define, and matches each member's name by exact
  case. Documents with such a member, such as `run_id`, start the run. A document whose
  `must_understand` lists a member that qory does not read stops as one that breaks its
  schema; for the next-session answer, the run closes `failed`, exit 1. qory reads the
  agent's `verdict.json` and the run API's answers by exact case too, and checks no
  `must_understand` in them.
- The verdict format takes a verdict kind and a point action that a later version adds:
  a kind of lower-case letters, digits and hyphens, and an action of lower-case letters,
  digits and underscores, each starting with a letter and at most 64 characters. qory
  takes an agent's verdict with a kind it does not know as not passed, so no draft
  follows. Over a red full suite, or a suite that did not start, qory posts it to Qory
  Apiary as `escalate`, with the agent's points and the suite's point added. `qory run
  verdict` takes only `passed`, `changes-requested` and `escalate`, and only the actions
  `answer`, `run_again` and `go_back`.
- `qory run pool` acts on a signed 403 or 409 from Qory Apiary whose body it cannot read
  by its status alone: it keeps the dispatch and sends the release again, or `dispatched`
  again while the lease lasts. A machine end stops on a signed 400, 403 or 404.
- An `artifact_types` message whose first line has more than 98 characters shows each
  long key or type name shortened on that line and in full on its last line.
- `qory work-item show`, `qory artifact pull` (`index.json`, the files of a version and
  their names) and the message of `qory artifact push --withdraw` for a version that a
  person uploaded write each hidden character as `<U+XXXX>`. A hidden character is a
  control or format character except newline, tab, the zero width joiner and non-joiner,
  or a line or paragraph separator. A carriage return before a line feed stays as it is.
  Qory Apiary keeps the stored text unchanged. `.json` files stay valid JSON, any other
  file that is not valid UTF-8 or has a NUL byte stays as it is, and an escaped file is
  downloaded again on each pull. A work item or an
  `index.json` from the run API that is not valid JSON text stops the command with the
  cause alone, such as `The run API sent a work item that is not valid JSON text.`
- A run from a run code runs the step `workflow`, in place of `explore`: it starts the
  workflow that the run documents set, whichever workflow of the process Qory Apiary
  starts. The documents name what the run is for in `subject`, with a `kind`, such as
  `work_item` or `ticket`, and an `id`, in place of `work_item`, and may set a
  `trigger`, such as `take_in`, which qory reads and changes nothing for. qory checks
  `inputs.domain` and `inputs.work_item.id` only for a subject of the kind `work_item`,
  and only such a run works on the branch `qory/<work item id>`. Documents with the step
  `explore` or the member `work_item` stop the run after the redemption, exit 1, with `it
  breaks documents.schema.json`. Documents of a step other than `workflow`, and
  documents with neither `workflow` nor `harness_hidden`, which stopped with
  `set a workflow for the workspace in Qory Apiary, then take the work item in again:
  …`, stop with `it breaks documents.schema.json` too.
- The `config.toml` of a Codex home, and of a walled Codex run, sets
  `web_search = "disabled"`. Without the key, Codex 0.169.0 turns web search on: cached,
  or live in a run with `--sandbox danger-full-access`, such as a walled run.
- The `config.toml` of a Codex home, and of a walled Codex run, sets
  `features.unified_exec_tty = false`. A shell started with a terminal takes commands
  through `write_stdin`, for which Codex runs no `PreToolUse` hook. A Codex agent can no
  longer start an interactive shell with a terminal.
- qory stops every Codex run, walled or not, before the agent starts, when its Codex
  arguments before `--` contain `--dangerously-bypass-hook-trust` or `--trust`, each also
  with `=`, set `hooks`, `features.hooks`, `features.codex_hooks`,
  `features.unified_exec_tty` or `projects` with `-c` or `--config`, a key under one, such
  as `hooks.Stop`, or the table `features`, or pass `hooks`, `codex_hooks` or
  `unified_exec_tty` to `--enable` or `--disable`. The error has two lines, ``Remove the
  `<flag>` flag and its value from the run's Codex arguments.`` and ``In this run, qory
  reserves `<key>`; the run takes no value for it from the arguments.``, where `<flag>` is
  `-c`, `--config`, `--enable` or `--disable` as typed and `<key>` is the key, such as
  `hooks.Stop`, or `features.<feature>` for `--enable` and `--disable`. For the table
  `features` in a run without a wall, the second line is `` `features` is a table that
  contains `features.hooks`, which qory reserves in this run. `` The key is on the second
  line, so the first line does not grow with the key. `--trust` stops the run with
  ``Remove `--trust` from the run's Codex arguments.`` and the next line `` `--trust`
  saves trust for a project folder with no trust setting, and Codex then reads the
  folder's `.codex/config.toml`, which can set `features.hooks = false`. `` `codex exec
  --trust` writes that trust into `$CODEX_HOME/config.toml`. Before, a run without a wall
  stopped on most of them at Forager's check, with Forager's lines, and passed a key under
  `hooks`. A walled run stopped on `hooks.state` and `hooks={…}`, and passed the other
  keys under `hooks`, such as `hooks.Stop`. Every run passed `--trust`.
- A run from a run code whose workflow documents contain no `run_settings` stops before
  anything is installed or fetched, with `The run settings set no runtime, so the run
  did not start; the code is used.` and `qory runs one of claude and codex.` Until now,
  such a run started on `claude`. Workflow documents start an agent session, so they
  require `run_settings` with a `runtime`. Documents whose `run_settings` are null, or
  whose `runtime` is missing, empty or null, stop with the same line, where they stopped
  with `it breaks documents.schema.json`. A workflow runs on the runtime of the
  workspace, or of the workflow's settings when they set one, which Qory Apiary sends.
- A run from a run code runs only on `claude` and `codex`, the runtimes that have a
  descriptor in Forager's `runtimes.json` and that qory installs. On any other runtime,
  such as `gemini`, `opencode` or `cursor`, it stops before anything is fetched, with `qory
  runs a run code's workflow on one of claude and codex,` and the next line `and not on
  <runtime>; the code is used`. Until now, a run on `gemini`, `opencode` or `cursor`
  started, with no install of the runtime.
- Three texts name what each key is. `qory run pool` with a key not enrolled for a pool
  stops with `Enrol an access key with a code made for the pool: this key was enrolled
  without one.` A git source that is not https in a run that you start through a gateway stops
  with the fix alone on line 1, `use an https URL for <source> in <file>.`; the example URL and
  the cause follow on lines 2 and 3, and for ssh the cause is `ssh would sign in with your
  private keys in ~/.ssh, outside the gateway.` A run that Qory Apiary started has the cause
  alone, `<source> in <file> is not an https URL; qory fetches git sources only over https`.
  With a hidden harness, the line is `The URL of <source> is not an https URL; qory fetches git
  sources only over https; the code is used`. The help of `qory access-key enrol` says "this
  machine's access key", and that enrol stops with an error when `access-key-secret` exists.
  `docs/run.md`, `docs/harness.md` and the harness contract README call the harness keys of a
  machine's `qory.yaml` "machine harness settings".
- The push step stores the outputs of the session, in place of a version of `branch`. The
  step checks the head of the branch on the forge before it pushes. A head that is not the
  commit the run expected ends the run `failed` with the code `push_head_changed`, after a
  session that passed, failed or timed out. The push replaces the branch only when its head
  is a head that the work item's record has for a cancelled run (one head for each push), or
  for the start's run after the start with no version to confirm it, and that descends from
  the start commit, with a lease on that head. qory fetches the history of the branch head
  only when the record lists that head as one of these, and then checks that it descends
  from the start commit. The push stops with `push_head_changed` when a commit of a run that
  nobody cancelled, except the commits that count as a cancelled run's, is that head or below
  it and is not the start commit or below it: the lease never drops such a commit. qory reads
  that with one `git rev-list` on the fetched history. A span of more than 10000
  commits stops the push the same way. qory stops on a head below, above or beside a
  recorded head, with no fetch. A run starts at the newest commit that an earlier run pushed
  and a person did not cancel, when that commit descends from the commit of its start
  version.
- A delivered output's member that `pushed-base-branch` marks has the name of the target
  repository's default branch, read when the run fetched it. A name of more than 255
  characters gives an empty string.
- A module manifest can declare `submit_program`, a command of the module that opens the
  draft pull request. A composed harness has one; a second declaration stops the compose.
- A run with neither a run code nor a run key gets `$QORY_HARNESS_HOME/inputs.json` with the
  member `qory` alone, as a run with a run key does, so every `qory run` has the file before
  its session starts, and a hook of the harness finds the run's id in `qory.run_id`. In the
  file of such a run, `qory.start_artifacts` is `""`. While such a run without a wall, or
  one with `--home` or `harness.home`, is open, `qory harness compose --check` reports
  `inputs.json extra` and `outputs.json extra` and exits 6. It passes again when the run
  ends.
  Such a run has `qory.outbox`, the outbox in its copy, when its harness has a submit
  program and the run may write and works in a copy of a git checkout; a person's unwalled
  run and a read run have no `qory.outbox`.
- A session of a run with neither a run code nor a run key hands the draft's title, text and
  the step of each commit to the submit program in its pull-request output,
  `.qory/outbox/pull-request/pull-request.json` under the folder in `qory.outbox`. A commit
  with no step is `unreviewed`. qory reads the file inside the copy: a link as the file, or
  a link that leads out of the copy, ends the read. qory drops each of these, with a line
  that states the cause and the values: a title with a control character; a title with no
  character that is not a space, U+200C or U+200D; a title, text or step that is over a
  limit of a draft; a text with a NUL character or a line that is a marker of the draft's
  block (`<!-- qory:start -->` or `<!-- qory:end -->`); a step with a character that stops a
  title; and a step whose key is not a full lower-case commit id. One rule covers a title, a
  step and the name of a machine step: a control character, a format character other than
  U+200C and U+200D, and U+2028 and U+2029 stop a title or a step, and a name loses them.
  U+200C and U+200D, as in an emoji sequence, stay.
- qory adds `/.qory/outbox/` to the checkout's `.git/info/exclude` for a run with an outbox
  on the branch of its work item, so `git add -A` and `git commit -a` leave the outbox out
  of a commit. A commit of the run that has a path under `.qory/outbox/`, in any letter
  case, as `git add -f` makes one, stops the push step before any push, and the run closes
  `failed`.
- A run from a run code starts no submit program, relay, container or write token for the
  forge's API: the push step pushes and stores the outputs, and the forge's adapter opens
  the draft pull request from the stored pull-request output. The `submit_program` of the
  composed harness is for a run with neither a run code nor a run key (a run with a run key and
  no run code pushes nothing locally and runs no program). For each repository, qory pushes
  the checked head of `qory/run-<run id>` to the remote origin's one push address with the
  person's git login, after the checks of every repository and before any program. qory
  pushes to `origin` by its name, so git's `insteadOf` rules apply once. It pushes nothing,
  and runs no program, when the remote has several push addresses or an address that is not
  a host and a repository path of a forge. Then it runs the program once for each repository,
  on the person's machine, outside the wall, with the person's login of the forge's command
  line, in a new session with no terminal, with the person's environment without any `QORY_`
  variable, and with `GIT_TERMINAL_PROMPT=0` and `GH_PROMPT_DISABLED=1`. The program never
  pushes. A run whose session did not pass, or that wrote no text in its pull-request
  output, gets the draft `none`. For each repository whose program returned a pull request, `qory
  run` prints
  `Pull request: <address>` as its last lines. The program gets the inputs `QORY_SUBMIT_*` and
  prints plain lines: the five `draft_` lines and a `commit_url` line for each commit. qory
  takes the draft from them, checks each line, and leaves out a line that it cannot use; it
  keeps no commit address. A program that ends with status 3 means that the person has no login of
  the forge's command line: the draft is `{"none": "login-needed", "exit": 3}`, qory prints the
  login command that the program prints as the first line of its standard error, and the
  branch stays pushed. A program that runs past 120 seconds is `program-timeout`. In this
  build no push check is registered, so a run with
  no run code and no run key pushes nothing, runs no program and prints `qory run: Push each
  branch by hand: the key and scope push checks of qory run are not registered.`, then one
  `Branch: <branch> in <folder>.` line for each repository with commits. A remote with
  several push addresses gets `qory run: Remove the extra push addresses of remote origin, so
  it has one.`, how to list the configured addresses with the file of each, how to remove
  the `pushurl` values of each file that `--show-origin` shows (`git config --file <file>
  --unset-all remote.origin.pushurl`, and a hand edit for a file whose path git prints in double
  quotes), what to do for a value that shows as `command line:` (unset `GIT_CONFIG_COUNT` and
  `GIT_CONFIG_PARAMETERS`, with the fish form, then run qory again), and `git remote set-url
  --push origin <address>`. A push that landed, followed by a failure to list the run's commits,
  gets `qory run: Open a pull request by hand if you want one: qory could not list the pushed
  commits.`, and the next line is that qory ran no program for that repository. A second
  run does the work again on a new branch. See The submit program in `docs/run-push.md`.
- The line of a push that landed with no version stored has the pushed branch: `qory pushed
  branch qory/<work item id> of <path> on <system>`. To go on, delete that branch. A branch
  whose head is not the commit the run expected stops the step before any push, with the line
  `Set the branch to the expected commit or delete it` and the branch, the head and the
  expected commit on the next line. To go on, do one of the two, then take the work item in
  again. Moving the branch back works when the `Expected:` line shows `the start commit`; with
  `this run's last push` it works only when Qory Apiary recorded that push, and otherwise the
  next run stops at the head check again, so delete the branch. Line 3 of the text is the loss:
  either way, the commits on the branch that no version has are lost. A branch that is not on
  the forge cannot be deleted: its line starts with `Create the branch at the expected commit
  on the forge`, has `Head: none`, and has the `git push` command that creates the branch. The
  next run creates a deleted branch at `target_version` when no version exists, and starts from
  the last version otherwise.
- A run of a work item starts at the head of the version of the target's artifact that its
  stage wrote last, or else of the version that a gate approved: the newest commit that the
  run which wrote the version pushed to the target, which the version's file has as its one
  top-level `reference` to that commit. A start that qory cannot confirm stops the run with
  `Report the run to the instance admin of Qory Apiary: no start found; the code is used`
  and the cause on line 2, such as `Version 2 of the artifact pull-request has 0 top-level
  references to commit 4b8e2f1a9c7d of github.com/example-org/shop, not 1.` The lines on
  a commit that is no commit, differs in `.qory` or fails to check out state the fact first:
  `The version that the run starts from has commit <c>, which is not a commit on <path> on
  <system>, so the run did not start; the code is used`.
- A run whose start version is the one that a gate approved starts at that version's commit
  and moves to the newest pushed commit that descends from it. That is the case for a run
  whose stage has no version that counts: a stage that wrote none, such as Verify, and a
  stage whose versions are all cancelled or followed by a withdrawal, even Build. With no
  approved version, or one that does not count, the run starts at what the run documents
  check out. When a run stays below a commit that another run pushed, its push fails with
  `push_head_changed`. The push replaces a head with a lease only when a person cancelled
  the run that pushed it, or when the run which wrote the approved version pushed it and no
  version confirms it. The lease push never drops a commit of a run that nobody cancelled
  that is above the start commit, except the commits that count as a cancelled run's. It
  does not check a commit that does not descend from the start commit: the push can drop it.
  A run whose stage wrote a version that counts starts at its newest one, even when another
  stage wrote a newer version, and moves to the newest pushed commit that descends from it.
  A version with a later withdrawal of its artifact that is not cancelled does not count.
  This covers a version that a gate approved too.
- Every run of a work item from a run code with a run API reads the work item through `GET
  /work-item` at its start, with or without a repository, as the stage's outputs come from
  it. A setup past its limit in that read names the step `the read of the work item`. A stage
  output type that is not a name of a-z, 0-9 and single hyphens that starts with a letter
  and has at most 64 characters stops the run: `Report the run
  to the instance admin of Qory Apiary: an output type is no name.` Until this
  change, only a run on the work item's branch read it.
- A run stops before the agent starts, with the line `Report this run to the instance admin of
  Qory Apiary.` and a second line `The list of pushed commits has <value>, which is not a
  full commit id, so the run did not start; the code is used`, when the work item's list of
  pushed commits has a value that is not a full commit id. qory passes only full commit ids
  to git.
- The middle model tier is named `balanced` in place of `fast`. The tiers are `light`,
  `balanced` and `thinking`. `${qory:balanced}`, `--tier balanced=<model id>`,
  `--tier-effort balanced=<effort>`, `harness.tiers.balanced`, a workflow's `tier: balanced`
  and the key `balanced` in the `run_settings.tiers` of a run's documents take it. qory
  refuses `fast` as it refuses any name that is not a tier, with the list of the tiers.
- A run from a run code reads its time limit from `time_limit_minutes` at the top of the
  run's documents. The documents have no `run_settings.time_limit_minutes` any more, and
  qory stops a run whose documents have one. `time_limit_minutes` is the only time limit
  of the run's session: a stack's workflow sets none. When the run documents have no
  `time_limit_minutes`, qory sets no time limit for the session. Qory Apiary writes 180
  minutes for a workflow with no Time limit. The limit counts from the agent's start, as
  `--timeout` does. At the limit the session stops, and the
  full suite's after step and the push step still run. The documents can
  also contain `shared_run` and `type_settings`. With `full_suite` true in `type_settings`,
  the session runs the full test suite when it ends, as The full suite in `docs/run-checks.md`
  describes; qory reads `shared_run` and changes nothing for it.
- The push step of a write run pushes through the run's push proxy, which sets the run
  configuration's push credentials alone, and the run's proxy no longer adds push
  credentials. A run with no push credential stops at the push with `This run
  has no push credential, so qory pushed nothing.` The fetch, the
  runtime's install, and the build of the target's image stay on the run's proxy.
- The build of a run's target image applies the instance's Largest environment image
  setting, which the run documents carry as `build.largest_prebuilt_image_bytes`, in decimal
  bytes. The limit applies to the repository's image, before qory adds Docker, Chromium,
  ffmpeg and the parsers. When that image is larger, the build stops before the tools step with
  `The repository's image is over the limit for an environment image.` on line 1,
  then the size and the limit in GB and in bytes, and removes an image the build made. An
  image of exactly the limit is kept, and without the member any size is kept. The last
  line of a successful build still prints the final size.
  See `docs/run-target-image.md`.
- A push check's container runs under the `runtime` of the `wall.images` entry that the
  run's policy selects, such as `runsc` (gVisor), when that entry has one. Before, it ran
  under the default image's `runtime` even when the run's container ran under another.
- A run with push checks stops before its setup, with exit 2, when the engine's `docker
  info` does not list the `runtime` that the checks' container runs under, such as
  `runsc`: `Install the container runtime on the engine, and run again.`, and on the next
  line the runtime. Before, the checks failed at the first push. An engine whose `docker
  info` fails lets the run go on, and so does a runtime name that Docker starts as a
  containerd shim: a `.` after a first part and no `/`, such as `io.containerd.runsc.v1`. A
  runtime name with a `/` that the list omits stops the run with `Fix the runtime name in
  wall.images, and run again.`
- The build of a run's target image keeps an image of any size when the documents set no
  `largest_prebuilt_image_bytes`, and its last line prints the size.
- The build of a run's target image stops, before it builds the image, when the base image is not Debian or
  Ubuntu 22.04 or 24.04, or has no `apt-get`: `use a Debian or Ubuntu image: the build
  adds Chromium only to these`. Alpine bases and other Ubuntu
  releases that built before are refused.
- The `agent`, `agent-docker` and `prebuild` images contain no agent runtime. The machine
  installs the runtime at run time, and Forager mounts it read-only at
  `/qory/runtime/<runtime>`. `qory image check` checks no runtime and prints no runtime
  line; Forager checks the runtime when a run starts. The build copies nothing from the
  agent image, and no image has `/qory/agent`.
- `qory artifact pull` and the commit that a run starts at take nothing of a name whose
  newest version, not counting cancelled ones, is a withdrawal. The working folder of a
  push check has, for such a name, the newest version that is neither cancelled nor a
  withdrawal, so a later push of the name is checked against what it had before.
- The first line of each compose error shows the fix, in at most 100 characters, and the
  indented lines after it show the cause and the values, as the errors of workflow hooks
  do. This holds for the errors of a module's manifest, push checks, variants, skills,
  files, settings, and tier placeholders, of a module's source and name, of a base stack,
  of a stack that `-f` fetches by reference, and of the URL checks of a run. A module that
  cannot be read starts with `Check that you can read the files of module <name>.`, and a
  tier list reads `light, balanced, and thinking`. Which input fails, and the exit status,
  stay the same.
- The first line of each error of a stack file, a stack reference (`-f`), a target, `qory.yaml`
  and `forager.yaml` that `qory run` and `qory harness compose` print at start, of the
  unknown or repeated key and the YAML alias that every file qory reads can have, of the
  `exports` section, of the program of an adapter or a tool, and of the push checks, shows
  the fix, in at most 100 characters, and the indented lines after it show the cause, as the
  compose errors do. Which input fails, and the exit status, stay the same.
- When the push of a run's work gets 403 from the run's push proxy, the first line of the
  error is `The push was refused (403).` The line `One of these most
  likely stopped it:` follows, then one line for each likely cause: the push proxy refuses
  a push that is not a plain push to the refs of the push credential (for example a
  signed push or a push with push options), and qory pushes to `refs/heads/<branch>`; the push credential has no item for
  `/<repository>.git/git-receive-pack` on the host, and the push proxy refuses every other
  host and path; or the forge stopped the push, by its permission for the push credential
  or a branch rule. The exit status stays the same.
- qory uses Forager 2052521e. Its gateway returns 403 for a git push through a credential
  that has no push ref, so a `git push` through a credential that forager.yaml defines
  with `env` or `file` gets 403. The push step of a write run goes through the run's push
  proxy, which sets only the run configuration's push credentials, so forager.yaml
  credentials do not reach it.
- A run with a run key or a run code, with no `--home` or `harness.home`, composes into
  `runs/<name>-<hash>/<run id>` under `qory/homes` in the cache directory, a home for that
  run alone, which qory removes when the run ends. Two runs of one checkout no longer
  compose into one home. The harness report moves to `runs/<name>-<hash>-report.json`
  there, so the first such run takes each module's commit again. A relative `HOME` counts
  from the folder qory runs in, so the home is an absolute path.
- `qory run` holds a lock on a home that is not for that run alone: your unwalled run's
  `.qory/harness`, and the home of a walled run with `--home` or `harness.home`. The lock is
  on the file `<home>.lock` beside the home, which records the run's id, qory's process id and
  the start time. The file stays after the run, empty: the run removes
  its text when it lets go. A second run of that home stops before
  it redeems its run code and before its compose, with exit 1 and `Wait for the run that
  uses this home to end, or set another --home or harness.home.`, then the holder and the
  home on the second line. `qory harness compose` and `qory harness remove` take the same
  lock and stop the same way. `qory harness remove` keeps the lock file and, for a home in
  the checkout, its line in `.git/info/exclude`, so `.qory/harness.lock` is all that stays
  of `.qory`. A home in the checkout is kept out of git before the lock
  file is made. Before, a second run's compose replaced the first run's home, its end
  removed the first run's copy of `inputs.json`, and a run code was spent before the stop. A
  run with a home for that run alone takes no lock. See `docs/run.md`.
- If a run from a run code may write the checkout, qory needs a wall, or the run stops
  after the compose, exit 1, and closes `failed` with `write_needs_wall`, since its agent
  would run as this machine's user. A run is such a run when neither `access` in its
  documents nor its workflow's access in the stack is `read`. A run you start yourself has
  no run code and still runs without a wall. See §Read workflows in `docs/run-reviews.md`.
- `qory artifact pull` and the working folder of a push check take, of each artifact, the
  newest version that the run API's artifact index does not mark `cancelled`. A version
  that a cancelled run made counts for no stage, and an artifact whose versions are all
  cancelled gets no folder. The start commit of a run skips a cancelled version of the
  target's artifact too. Before, all three took the newest version, cancelled or not. An
  index without the field `cancelled` reads as no version cancelled.
- qory builds with integrations 2a6a8996. The cause of the end code `push_scope_refused`
  includes any file outside `.qory/` that a session with no plan changes, unless the scope
  check that a module declares in `scope_checks` allows it.
- qory builds with Forager 3a8876d8 and integrations effc22aa. The run documents have
  `deliver` in place of `submit`.
- qory builds with Forager 57a8deb5 and integrations e4bf534a.
  - In a run configuration from Qory Apiary, the run's model key is
    `default_model_provider_credential_name`, which was `model_credential`, and each API
    credential has a `group`. In the next-session answer, a session's model key is
    `model_provider_credential_name`.
  - A run configuration whose API credential has `chosen` stops the run,
    `run_configuration_invalid`. When the active key reaches its limit, the gateway moves
    the run to a key with no known reset first, then to the key that resets soonest.
    Before, the key with `chosen` came first whenever it was usable.
  - In a run without a wall, qory prints the error for a Codex argument on two lines:
    the fix, which contains the flag, then the cause. See `docs/run-runtimes.md`.
  - Forager stops a run without a wall before Codex starts, exit 1, when `-c`,
    `--config`, `--enable` or `--disable` sets `features.hooks`, `features.codex_hooks`
    or `features.unified_exec_tty`. qory stops these arguments first, with the lines of
    a walled run: see the entry "qory stops every Codex run, walled or not" above.
  - Each session's environment has `QORY_SESSION`, the session's number in the run,
    counted from 1. Without a wall, Forager's value replaces any other. A walled run that
    passes `QORY_SESSION` by `wall.env`, `--env` or the harness's `env` does not start,
    `variable_reserved`, as for any other `QORY_` name.
- qory builds with Forager 92ccf768. The gateway does not start when a machine
  credential in `forager.yaml` has a path in `paths` that matches no request, such as a
  path with a `.` or `..` segment, and its line has the path. A run that the gateway
  closes because the model provider rejected a model key ends with the reason
  `model_key_switch` or `model_key_unauthorized`, two reasons of Forager's contract.
- qory builds with Forager f344b7a7.
  - A run keeps its wall only when a container of the run may still run; a network or
    folder of the wall that could not be removed no longer keeps it.
  - A session of Claude Code starts the program that qory installed, from
    `<runtimes>/claude/<version>`. Behind a wall, Forager mounts that folder read-only at
    `/qory/runtime/claude`, and `dev.qory.session.started` has the installed version as
    `runtime_version`.
  - Forager sets `DISABLE_AUTOUPDATER=1` in every launch of Claude Code, so it does not
    update itself. A value of it from the run, the machine or the harness no longer
    applies.
  - Forager denies 10 more variables of Claude Code, such as `CLAUDE_CODE_USE_GATEWAY`,
    `CLAUDE_CODE_REMOTE` and `BUN_OPTIONS`, that move its endpoints, load code or change
    its mode, and denies `BUN_OPTIONS` for every runtime. No value of the run's, the
    machine's or the harness's reaches the runtime.
  - For each git push over HTTP through its proxy, the gateway writes
    `dev.qory.run.target_write` to the run's record twice: first with the state
    `started`, then with one of `changed`, `refused` or `cut`.
  - `dev.qory.runtime.result` in the record has `usage`, the tokens of the launch so far:
    `input`, `output`, `cache_read` and `cache_write`.
  - The gateway sends `session`, the number of the open session, in each model keys
    report. A Qory Apiary that does not accept `session` answers `400`, and the gateway
    drops that report, cooldowns included, so deploy a Qory Apiary that accepts it
    before the gateway.
  - An image reference with a login, such as
    `user:pw@registry.example/agent@sha256:…`, shows as `registry.example/agent@sha256:…`
    in qory's lines, errors and the record. The manifest check no longer sends the
    login as a path to Docker Hub's registry.

- A person's walled run of Claude Code starts Claude Code on an empty configuration folder,
  as a walled run given a run key does: `CLAUDE_CONFIG_DIR` is `/tmp/qory-agent-home`, and
  its `projects` folder links to the run's transcript folder. Before, Claude Code read
  `~/.claude` and `~/.claude.json` in the image's `HOME`. A `CLAUDE_CONFIG_DIR` in
  `harness.launch.claude.env` no longer applies behind a wall. Claude Code gets none of the
  image's values of the variables qory removes on a run given a run key, such as
  `ANTHROPIC_*`, `CLAUDE_*` and `NODE_OPTIONS`, and the run stops when the image has
  `/etc/claude-code`. A read run also gets `/tmp/qory-artifacts` new and empty for its
  artifact files, and stops when the image has something at that path. An unwalled run is
  unchanged. See Claude Code behind a wall in `docs/run-runtimes.md`.
- On a walled run of Claude Code whose `ANTHROPIC_API_KEY` is the gateway's placeholder,
  qory writes `.claude.json` with the approval of that placeholder into the empty
  configuration folder, so an interactive Claude Code starts without asking you to
  approve the key.
- A walled run starts `codex exec` with `--sandbox danger-full-access` after `exec`,
  unless an argument before `--` sets a sandbox mode, bypasses one, or is
  `--approve-for-me` or `--not-so-yolo`, which Codex refuses beside `--sandbox`. Inside
  the wall every other sandbox mode of Codex fails before it runs a command. The prompt
  of a walled `codex exec` mentions the skill by its path,
  `[$<name>](/var/lib/qory-codex-home/skills/<name>/SKILL.md)`, not `$<name>`, when the
  composed harness has that skill. An unwalled run is unchanged.
- A walled Codex run starts Codex on a new home: `CODEX_HOME` is
  `/var/lib/qory-codex-home`, where qory binds `<user cache>/qory/runs/<run
  id>/codex-home` writable for Codex's sessions, temporary files and state database. qory
  writes `config.toml` with its additions, which mark untrusted the checkout, the working
  folder and each folder that a `-C` or `--cd` argument names, `hooks.json` with no hook,
  an empty `.env`, `environments.toml` and `AGENTS.override.md`, the harness's
  `AGENTS.md`, and copies of `rules/`, `skills/` and `agents/` into `<user
  cache>/qory/runs/<run id>/codex-fixed`, and binds each read-only at its path in the
  home. qory writes the harness's Codex hooks, those of `settings/codex/hooks.json` and
  then those of `settings/codex/config.toml`, into `hooks.json` of the folder
  `codex-fixed/etc-codex`, mode 0755, and binds that folder read-only at `/etc/codex`, in
  place of anything the image has there. Codex 0.170.0 runs those hooks as managed: with
  no stored hash, and also when a `hooks.state` setting turns them off. A walled Codex run
  copies the composed home's `skills/`, `rules/` and `agents/`
  with every link replaced by the file or folder it leads to, since Codex 0.167.2 passes
  over a `SKILL.md` that is a link. A link whose target lies outside the composed home,
  the folders of the harness's modules and qory's module cache fails the run with ``Remove
  the link `<path>` from the harness.`` and the next line ``It leads to `<target>`,
  outside the harness's modules, and a Codex run copies only files inside them.`` qory
  removes both folders when the run ends. Before, `CODEX_HOME` was the runtime's directory
  of the composed home, which a walled run binds read-only. A `CODEX_HOME` in
  `harness.launch.codex.env` no longer applies behind a wall. An unwalled run is
  unchanged. See Codex behind a wall in `docs/run-runtimes.md`.
- `qory gateway` keeps its runs when SIGINT or SIGTERM stops it: a gateway started again
  on the same directory within 120 seconds continues them, and the agent sessions behind
  it go on. Before, a run open at a gateway that stopped was over. The directory is
  `qory/gateway` in qory's state directory; keep it on a volume that outlives the
  gateway's container. The gateway that starts again also needs the same instance id,
  so keep `instance-id` beside `forager.yaml` and the machine's identity:
  `/etc/machine-id` on Linux, the hardware UUID on macOS, else the host name. qory
  replaces an `instance-id` made under another identity, and a gateway with a new
  instance id cannot attach the runs again, so they end.
- A run may have several model keys of one provider: when the provider returns `429` for a request at a key's limit, the
  gateway's proxy sends the request again with the next key. When every key is at its limit, the
  session stops the runtime and ends `paused` with the reason `model_key_limit`. A
  walled run of Claude Code binds a folder of the run's directory at
  `~/.claude/projects` in the agent's home, and the session sends the runtime's
  transcript as `dev.qory.session.transcript`. `qory run end --reason model_key_limit`
  stops with exit 2, as each of Forager's reasons does.
- On a dispatched walled run of Claude Code, qory makes `/tmp/qory-agent-home/projects`
  a symbolic link to `~/.claude/projects` in the container when Forager binds the run's
  transcript folder there, after the check that the agent's home is empty. Claude Code
  writes its transcripts through the link into the run directory, so the session sends
  them and a continuation of a run that ended `paused` starts Claude Code with
  `--resume`. Before, Claude Code wrote them in the agent's home alone, the session sent
  none, and a continuation started without a resume. Without the bind, qory makes no
  link. See `docs/run-runtimes.md`.
- A walled run that may write and has no run code works in a copy of the checkout, under
  `qory/runs` in your cache folder, and starts from your commit at `HEAD`, so it never gets write access to your
  `.git`. Its commits land on the branch `qory/run-<run id>`, which qory never checks out,
  or on a free name like it, such as `qory/run-<run id>-2`, when a branch has or blocks that
  name. qory fetches the commits under `refs/qory/run-<run id>` first and makes the branch only
  when it is new, so no branch of yours moves; when it makes none, the commits stay at
  `refs/qory/run-<run id>/branch`. One line prints that branch and any qory settings they change. The git session after the
  agent runs in the step `copy work out`, of kind `copy`, in the run's record. After an agent
  that succeeded, a step that ends `failed` closes the run `failed` with the step's exit code, and
  a step that a signal cuts closes it `cancelled`. A write run from a run code, as a pool
  starts it, gets no copy: it works in the checkout and pushes from it, as before. Such a walled
  run stops after the compose, exit 2, when its checkout or working folder is or contains your
  home folder or qory's state directory, as a read run with no setup does, or contains the
  folder of the runs' copies, `qory/runs` in your cache folder. A read-write
  `--mount` or `wall.mounts` entry stops a run in a copy. A folder that is not a repository gets
  its regular files back, and so does a run with a run key that lists no repositories, in a folder where
  `git init` ran with no commit. Every such run starts with your `.qory/artifacts` and
  `.qory/work-item.json`, and gets `.qory/artifacts` back. New stops, each with its fix first: a
  local repository with no commit, a working folder absent from `HEAD`, a partial clone, a
  run or compose in a folder of a run's copy,
  a run in a folder that is not a repository
  and is or contains your home folder or qory's state directory, or contains `qory/runs` in your
  cache folder, and a write run in a copy that
  lists repositories on an image without a program of the git session, which stops in the setup step
  `Check tools`, before the agent, with `install <program> in /usr/local/bin, /usr/bin, /bin: …`. A copy that stays has its `.git` renamed to `.git-from-run`. Work that the run's branch
  does not have comes back under `refs/qory/run-<run id>` in your repository, or the first free
  `refs/qory/run-<run id>-<n>`: each branch and tag the run made or moved, also at a commit you
  have, such as a tag of your commit, its stash, a detached
  `HEAD`, commits that only a reflog reaches, and the working tree as a commit on `HEAD` when the
  session makes no commit on the branch, as in a sparse checkout. Each submodule's commits and
  changes come back under the same prefix in your git folder of that submodule, fetched before
  your repository's, so a failed fetch into a submodule leaves your repository without a ref of
  the run, and each fetch that failed or did not run prints a line of at most 2000 characters
  with its fix. When `git worktree list` fails, qory makes no branch, and the commits stay under
  the prefix. A repository inside a submodule that is a link or goes through one, is more than 8
  submodules deep, or has no `.git` and a folder that is not empty keeps the copy. The git session
  reads a submodule's changes through a git folder that it makes, with an empty configuration,
  so no filter, hook or fsmonitor that the run wrote in the submodule's configuration runs. It
  reads the refs and reflogs of the copy with settings that run no pager, fsmonitor,
  signature check, signing program or hook in a hooks folder that the run set in the copy's
  configuration, and with commands that fire no hook event, as git 2.55 runs a hook set with
  `hook.<name>.command` even with the hooks folder off. The line of the
  branch adds `The run's other refs are under <prefix>: list them with git for-each-ref <prefix>.`
  The git session gives itself read access to the files and folders it owns, so a file of mode 000
  that the agent made comes back. The git session leaves each file of more than 100 MiB out of its
  commit, and the copy stays with `left out of the run's commit, as each has more than 100 MiB: ….
  They stay in the run's copy.`, which lists the first 50 files and the count of the rest; a
  commit of the agent keeps its files. A bundle may have up to
  8 GiB, and its check and fetch have 10 minutes and a minute more per GiB, at most 60 minutes. A
  repository the run made keeps the copy, with `part of the run's
  work did not come back: the copy has a nested repository the run made.`, other work that git
  could not add to the commit keeps it with `part of the run's work did not come back: the copy has
  changes that git could not add to the run's commit, such as a file another user owns, a change
  in a submodule, or a file under ignore rules that the setup wrote.`, as does any other path that
  the commit leaves out and no ignore rule covers, such as a file in a folder with an empty `.git`.
  So does a file that the agent wrote or changed under the setup's ignore rules, also those of a
  repository that the setup cloned, and a commit in a repository in a folder that those rules
  ignore, also a bare one: the line then ends with `Changed under the setup's ignore rules: ….`,
  which lists the first 50 files and the count of the rest. After a setup that wrote or changed a
  `.gitignore`, made a repository, also in a folder that your rules ignore, or left a folder that
  qory could not walk, such as one more than 64 folders deep, the container
  `qory-record-<run id>` records the second in which the setup ended, and a file counts by its change time, which the agent cannot set back as
  `touch -d` sets a file's time. With `wall.setup: inside`, no record runs, and such a file keeps
  the copy with a line that lists none. A file in a folder named `node_modules`, `.venv`, `venv`,
  `__pycache__`, `target`, `build`, `dist`, `.gradle` or `.next`, the `.git/index` of a repository
  that has what its `HEAD` has, and a file that the agent deleted, keep nothing behind, but a
  commit, a new ref or object, or a new repository in such a folder keeps the copy, and so does
  one in a folder that your rules ignore, also a folder there that the agent closed or that
  the session can enter but not read. A fetch or a reset to `HEAD` that writes only
  `FETCH_HEAD`, `ORIG_HEAD` and the reflogs keeps nothing behind. A git folder that the agent
  builds by hand without a `HEAD` file and `objects` and `refs` folders is not checked in a folder
  that ignore rules cover. A file
  whose name has a line break, under an ignore rule that is not yours, keeps the copy. A host
  clock set back between the setup and the agent can hide a change, and the work is then lost
  with no line. A `.gitignore` that ignores itself, which the setup writes into a submodule with
  an old modification time, as `tar` or `cp -p` do, is not in the record: the copy stays, and the
  line lists no file. A container of the run that
  could not be removed keeps the copy too, and brings nothing back. A first signal leaves the
  return of a local run at most 30 minutes, and `qory run` prints that time. A read run with a setup also
  works in a copy, read-only for the agent, and nothing comes back from it. A read-write
  mount stops a read run too, and so does a read run with no setup at your home folder.
  `make the mount … read-only` replaces `mount a narrower folder` in the line of a read-write
  mount of your home folder. `qory image check` tests that git is 2.32 or later and that `cat`,
  `chmod`, `comm`, `cp`, `find`, `grep`, `mkdir`, `mv`, `readlink`, `sh`, `sleep`, `sort`, `stat` and `tr` are there, in `/usr/local/bin`, `/usr/bin` or `/bin`. See A run that may write works in a copy in
  `docs/run-push.md`.
- A walled run with no run key, `--home` or `harness.home` composes into
  `qory/homes/runs/<name>-<hash>/<run id>` in your cache directory, a home for that run alone, and
  `qory` removes that home when the run ends. A second run of a checkout no longer empties the
  first run's home, and neither does `qory harness compose`, `qory run` or `qory harness remove`
  with `--home` set to `qory/homes`. The harness report stays per checkout, at
  `qory/homes/runs/<name>-<hash>-report.json`, so a module keeps its pin between runs.
- `harness.links: checkout` no longer stops a walled run, which gets no link. A walled run with no
  run key on gemini, amp, opencode, cursor or copilot prints one line before the agent starts, with
  `run with --wall none` first and what of the harness those programs read from the checkout alone:
  gemini the skills, agents, commands, instructions and `files` entries, amp the skills, instructions
  and `files` entries, opencode the instructions, cursor the instructions and `files` entries, and
  copilot the hooks, instructions and `files` entries. With `--home`, `harness.home` or
  `harness.links: none`, the line starts with `remove --home, harness.home and harness.links: none`.
- A plain folder whose `.qory` has only `artifacts` and `work-item.json`, and a commit with a file
  named `.qory`, no longer print
  `left out of the copy back to your folder: .qory.` or `left out of the run's copy: .qory.`.
- The copy back of a run in a folder that is not a repository no longer stops at a file or
  folder that qory cannot read or write. It leaves that entry out, copies back the rest, and
  prints `left out of the copy back, as qory could not read or write them: …`, with the first
  50 entries and the count of the rest, and the copy stays. What the run writes in a folder named `node_modules`, `.venv`, `venv`,
  `__pycache__`, `target`, `build`, `dist`, `.gradle` or `.next` comes back and counts nothing
  toward the limits of 100000 files and 8589934592 bytes. Those folders have a separate limit of
  1000000 files and folders, each such folder included, and 32 GiB in all. Past it, qory leaves
  them out, prints `left out of the copy back, as the folders that builds and package managers
  write have more than 1000000 files and folders or 32 GiB in all: …`, with the first 50 folders
  and the count of the rest, keeps the copy, and `qory run` exits 1. The line of what the copy
  back left out, such as links, lists the first 50 entries and the count of the rest too.
- When you and a run in a folder that is not a repository both changed a file, qory writes the
  run's version beside yours as `<name>-from-run`, or with a number after that when the name is
  taken, and prints `you and the run both changed these files: yours stay, and the run's version
  of each is beside it with -from-run: …`. The same goes for `.qory/artifacts` after any run. A
  file that the run deleted and you changed stays and is listed with `the run deleted these
  files, which you changed, so yours stay: …`. Neither keeps the copy any
  more.
- The git session of a walled write run in a copy runs in a container that qory starts with
  `docker run`, from the run's image, as the wall's user, with the wall's container runtime when
  one is set, no network, no capability, and binds of the copy and its bundle folder alone. It
  joins no gateway. It has at most 4096 processes, and the agent's limits of memory and processors
  when the wall sets them. Its time limit is 5 minutes, plus a minute for each 20,000 files, folders and
  links in the copy and a minute for each 2 GiB its files take on disk, at most 60 minutes, so a walled
  write run in a copy can run that long past its time limit. When the gateway closed the run during the agent's session, when the agent's
  join returned an error after the agent may have run, when the step `copy work out` could not
  start, or when the wall removes the agent's container only at the close, the work comes back
  too: qory runs the git session after the close, with no step `copy work out`, and a failure
  changes only `qory run`'s exit status. A step `copy work out` that could not start after an
  agent that succeeded closes the run `failed` with -1, and `qory run` exits 1. A setup
  container that could not be removed after an agent that succeeded closes the run `failed` with
  -1, or `cancelled` when a stop cut the removal, brings nothing back, and `qory run` prints the
  removal's error and exits 1.
  When a container of the run could not be removed, qory prints `a container of the run could
  not be removed and may still run and write the copy, so nothing came back from the run`; a
  network or a private folder of the wall that stays brings the work back.
- A run that lists repositories starts in an empty folder as well: qory runs `git init`
  there, then fetches. A folder that is not empty and is not a git working tree still
  stops the run.
- A module may group its skills in folders, at any depth, and qory writes each skill flat
  for every runtime, at `skills/<name>`. A skill's name is its last folder. Two skills in
  one module whose names are equal or differ only in case stop the compose. See
  `docs/harness.md`.
- A skill or command of a workflow may be named `workflow-<name>`, while the stack and
  `process.yaml` keep `<name>`. A run from a run code starts the first of these that the
  runtime can start: the skill `workflow-<name>`, the command `workflow-<name>`, the skill
  `<name>`, the command `<name>`. A plain name works, and when a harness ships both names,
  the prefixed one runs.
- A workflow's name in a stack has at most 55 characters, so `workflow-<name>` has at most
  64 characters. A longer name stops the stack's check.
- The compose fails, exit 2, for each entry of a stack's `workflows` that no module of
  the stack composes as a skill or command under either name.
- A run from a run code whose composed harness has no skill or command of the
  workflow under either name closes `failed` with the reason `workflow_not_in_harness`, not
  `no_session`, and its line shows the target's path after the checkout's harness.
- `bind` nests roles by kind: `bind: {agents: {coder: rails-coder}}`. A flat key stops
  the compose with `Write bind as bind.agents.coder: rails-coder in qory.yaml: bind keys
  are kinds, and agents/coder is a kind and a role.`, and a list as a role's value stops
  it too. The harness section of a run code's documents writes `bind` the same way.
- A reference to a role that nothing fills ends with `which no module ships or provides
  and the stack does not bind`. When a module provides the role with an entry that an
  `exclude` or an `only` left out, it ends with `which module web provides as agent
  core-developer, which module core leaves out`, one line per such module.
- For Claude Code, the checkout gets `.claude/rules/qory-harness.md`, a link to the
  home's `AGENTS.md`, in place of `.claude/CLAUDE.md`. qory writes no file named
  `CLAUDE.md`. A repository's `AGENTS.md` now loads in a session of Claude Code
  2.1.277 or later when the repository has no `CLAUDE.md`. Rules the repository keeps
  in `.claude/rules` stay beside qory's. The claude launch line appends
  `${dir}/launch/AGENTS.md` in place of `${dir}/launch/CLAUDE.md`. A module's
  `files/claude/CLAUDE.md`, `files/claude/AGENTS.md` or
  `files/claude/rules/qory-harness.md`, or a file at `files/claude/rules`, fails the
  compose.
- The `agent` image contains Claude Code 2.1.316, up from 2.1.273.
- The `agent` image is the one standard image for a run. It adds Chromium, Noto's fonts
  for Latin and other scripts, CJK and color emoji, `ffmpeg` and `ffprobe`, ImageMagick,
  `qpdf`, `rsvg-convert`, Graphviz, Tesseract OCR with 28 languages, `pandoc`,
  Python 3 with PyYAML, Requests, Beautiful Soup, lxml, cssselect, Pillow, openpyxl and
  python-docx, `jq`, `yq`, `curl`, ripgrep, `sqlite3`, `zip`, `unzip`, `xz`, `file`,
  `tree`, `less`, `bc`, `envsubst`, `rsync` and `patch`, from the same Debian snapshot.
  `images/agent-go`, with the images `agent-go` and `agent-go-docker`, is removed: build
  an image with Go FROM `agent` or `agent-docker`. See Qory's images in `docs/run.md`.
- Claude Code runs with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`,
  `CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1` and
  `CLAUDE_CODE_MAX_RETRIES=15` in every run, walled or not, and the `env`
  of its `--settings` copy sets all three. Forager fixes the three values,
  so a value from the server's run configuration, `--env`, `wall.env`,
  `env` in `qory.yaml`, the `env` of `harness.launch.claude`, a settings
  fragment, a module's export or the shell `qory run` starts in is not
  used. Claude Code retries a failed API request up to 15 times, up from 10,
  so a run goes on through a longer outage of its proxy, such as a restart
  of a separate gateway.
- In a run from a run code, `events.jsonl` in the run's record has
  `dev.qory.runtime.text` for each text and thinking block of the main
  conversation, `dev.qory.runtime.tool_result` for each tool result the
  model gets, and `dev.qory.runtime.tool_denied` for each tool call
  denied without a prompt. Each event from Claude Code's output has
  `line`, its line number in Claude Code's standard output. A text or a
  tool result over 64 KiB is cut and has `truncated: true`. Every other
  string of an event is cut at 64 KiB too, but `result` of
  `dev.qory.runtime.result`, and an event that fails its schema is left
  out, so neither ends the run. In every run
  of Claude Code, `dev.qory.runtime.tool_started`, `tool_finished` and
  `tool_failed` have `summary` for a built-in tool that Forager's
  descriptor lists, such as a Bash call's command.
  `dev.qory.runtime.message` is gone.
- With `wall.engine_proxy_file` set, a run's wall creates the agent's and the relay's
  containers with `--pull=never`: a missing one of those images fails the run with
  `Pull the image on this machine before you set the engine proxy: …`. Pull them, and
  the image of `wall.prebuild_image`, on the host before a run; a missing image of
  `wall.prebuild_image` fails the build with the engine's error for the pull. See The engine proxy in
  `docs/run.md`.
- The steps of a run before the agent's start, from the fetch of its repositories to the
  setup commands, may take 30 minutes together, and no setting changes that. A run past
  the limit closes `cancelled` with the reason `timeout`, exits 124, and prints a fix for
  the step that was running, then `the run was cancelled during <step>:` and `the steps
  before <runtime> starts may take at most 30 minutes`. A run from Qory Apiary prints
  these two lines alone. See Time limits in `docs/run-settings.md`.
- A run with a run key or a run code fetches every git source of its harness through the
  run's stack proxy: the stack, its modules, and the modules of the checkout's file,
  also when the checkout's file is the whole harness. The run's host proxy, with the
  run's credentials, fetches only the run's repositories, and closes before the compose.
  A harness source on a host that neither `gateway.stack_hosts` nor the run
  configuration's `stack_hosts` lists stops the run, exit 1, with `check that <url> has
  the branch, tag or commit <ref> and that gateway.stack_hosts in the gateway's
  forager.yaml or the run configuration's stack_hosts lists <host>, …`, or `add the host
  of <source> to gateway.stack_hosts in the gateway's forager.yaml or to the stack_hosts
  of the run configuration that Qory Apiary sends, …` when the harness is hidden. A URL
  of the checkout's `extends`, of a module of its harness, or of a stack reference in
  `-f` with a user part, an `@` before its path, a host with a character outside ASCII,
  or a URL that qory cannot read stops the run before the source is fetched, exit 2. The
  stack proxy sets the harness credentials, those with `purpose: harness`, of the run
  configuration that Qory Apiary sends, so add a harness credential for a private
  harness repository to that run configuration.
- A run from a run code whose documents contain a harness writes it to `harness.yaml` in
  the run's folder and composes it in place of the checkout's file. qory fetches the
  stack it extends and every module from another repository through the run's stack
  proxy, which passes only the hosts of `gateway.stack_hosts` in `forager.yaml` and of
  the run configuration's `stack_hosts`. A source of the document that is not https,
  has a user part or an `@` between `://` and the first `/` after it, has a host with a
  character outside ASCII once its percent-encodings are decoded, has a URL
  that qory cannot read, or has a path that is absolute, the repository's root or leads
  out of it stops the run before anything is fetched, exit 2, with a line that starts
  `set <source> of the harness in the workspace's settings in Qory Apiary …` or another
  fix there. A module source in the stack's file whose URL has a user part, an `@`
  before its path, a host with a character outside ASCII, or a URL that qory cannot
  read stops the run before the modules are fetched, exit 2; one that is not https
  stops it, exit 2, when qory comes to fetch it. When the documents contain no harness
  and the checkout has no `qory.yaml` or `harness.yaml`, the run stops with exit 1:
  `The run's documents contain no harness and the checkout has no qory.yaml or harness.yaml;
  the code is used`. A failed fetch of the run's repositories, and a stop of a hidden harness's
  compose, has the cause alone and ends with `; the code is used`. The lines about a source
  in the workspace's settings, before anything is fetched, keep their fix.
- When the documents of a run from a run code set `harness_hidden` to true, a line, an
  event of the run's record and an error show every harness source by a phrase and each
  module by its name, in place of a URL, a ref and a folder, for the documents' harness
  and the checkout's file alike, such as `qory run: fetched the base of the workspace's
  harness at <commit> in 0.4s`, a file by its path from the stack's folder, such as
  `README.md in the base of the workspace's harness`, and none of git's output. The
  clones are in folders of `<run>/sources` named by a hash of the URL.
- `qory run pool` starts each dispatch it claims with `qory run --run-code-file /dev/fd/3
  --gateway <gateway_url>`, as a machine that a provisioner creates does, and each run
  reports its outcome itself. While the run runs, the pool sends dispatched every 60 s;
  it stops the run when Qory Apiary ends the dispatch or the claim's
  `max_lifetime_minutes` pass. Once the run ends, the pool uploads the run's output as
  the dispatch's machine log, once: at most the last 768 KiB, with each line that
  contains `qak_`, `qrk_`, `qecr_`, `qecn_`, `qecp_`, `qecg_`, `qeci_`, `qecd_` or `qecm_`
  replaced. If the upload fails, the pool logs a line, and the run's end does not change.
  After the machine log, the pool reports the dispatch's machine as gone, the machine end
  `gone`, so Qory Apiary frees the dispatch's slot of the node pool once the dispatch
  ended, not `max_lifetime_minutes` and 60 minutes later. It also sends `gone`, with no
  run started, for a dispatch whose first dispatched gets 410 `gone` or 409
  `lease_expired`, and for one whose release gets 409 `machine_exists`. A `gone` that
  fails is sent again after a wait that doubles from 1 s to 60 s, or after a 429's
  `Retry-After`, until Qory Apiary returns a signed 204, 400, 403 or 404, after which
  the same report cannot succeed. Until then, the journal `dispatches` in the pool's
  folder contains the dispatch at the phase `ended`. When the pool stops, it sends
  `gone` once more, for at most 10 s; a `gone` that has not got a signed 204, 400, 403
  or 404 when the pool stops is sent again at its next start, beside the claims. A
  release that fails, with no response, an unsigned response, a fourth signed 429, a
  server error or another refusal, leaves the dispatch in the journal at the phase
  `claimed`, and no run starts for it.
  While the pool runs, the release is sent again after the same waits as `gone`, until
  Qory Apiary releases the dispatch or returns 410 `gone`, 409 `lease_expired`, 409
  `machine_exists`, which `gone` follows, a signed 400 or 404, or a 403 that reads as
  `forbidden`. A release left when the pool stops is sent at its next start. A restart
  of the pool stops a run left from a crash of the pool, removes the containers and
  networks of its wall, and reports its machine as gone. It sends SIGTERM to each
  process of the run's session, then SIGKILL to each one still there 30 s later while
  the run still holds its lock.
  It signals a session only when it can prove that the session belongs to the run;
  otherwise it keeps the run and prints why. The pool section of `forager.yaml` takes
  `runs` (how many runs this host runs at once; 1 when not set), `registry` and
  `run_config`. With `prebuilds`, `harness_ref` or `harness_path` in it, qory stops
  with `Remove the key, or rename it to one forager.yaml reads.`, then `Key "<key>" is not
  one forager.yaml reads.` and `It is at line <n> of <file>.`
- qory treats an enrolment code, `qecn_`, `qecp_`, `qecg_`, `qeci_`, `qecd_` or `qecm_` in
  any letter case, as a secret, as it treats `qak_`, `qrk_` and `qecr_`. Where qory prints
  a phrase in place of a value or a name that contains one of those, it prints "(a value
  that contains an enrolment code)" or "(a name that contains an enrolment code)" for one
  that contains an enrolment code and none of the other three: in the rows of
  `qory config`, the refusals and the compose output among them. The log of
  `qory run pool` writes `[hidden]` in place of a message or value that contains one, the
  pool leaves out a line of a run's output that contains one, and it sends Qory Apiary no
  request that contains one.
- `qory run` composes the harness before the agent starts, as `qory harness compose`
  does, into the same home, and takes its `-f`/`--file`, `--model` and `--tier`. It prints
  `qory run: composed <n> entries from <m> modules for <runtime>` on stderr. You no longer
  run `qory harness compose` before `qory run`.
- `qory run` opens the run at its gateway before it composes the harness, and closes the
  run with the run's outcome once the session ends. `--timeout` counts from the agent's
  start, so it covers the session alone. A compose that fails closes the run as failed
  with no session started (`no_session`), and qory prints the path of the run's record
  after the error line. A signal, or the limit of the steps before the agent's start,
  cancels the run before the agent starts, exit 1 or 124.
- The record's `dev.qory.session.started` lists the harness's git sources, each with the
  full commit the compose used.
- Given a run key, `qory run` reads a module or a stack that a file in the checkout lists
  by a path only from inside the checkout, every link resolved, and fetches the git
  sources of those files over https only. It reads no `git` or `env` key of the checkout's
  `qory.yaml`, and no machine key under `harness` such as `model` or `launch`. It reads no
  harness report of an earlier compose either. A source that breaks a rule stops the run
  with exit 2.
- With a run key or a run code, `qory run` composes the harness outside the folder it
  runs in, into a home under `qory/homes` in your cache directory, such as
  `~/.cache/qory/homes/<name>-<hash>`, unless `--home` or `harness.home` in your
  `qory.yaml` sets another. The compose writes nothing into the folder: no `.qory/harness`, no
  link and no line in `.git/info/exclude`, in a folder that is not a git working tree as
  well. A home inside the folder stops the run with exit 2 before anything is written,
  behind a wall or not: `set --home to a folder outside <dir>: …`. This stop replaces
  the one of a walled run of Claude Code with a run key on a home inside the folder,
  which came after the compose. A run without a run key and without a wall composes as before.
- A walled run with no run key composes its harness as a run with a run key does: into a home
  under `qory/homes` in your cache directory, unless `--home` or `harness.home` in your `qory.yaml`
  sets another, and the container has that home read-only. Before, it composed into the copy, and
  a walled run of Claude Code stopped with `Move the plugin <folder> to a directory no walled run
  writes`. A home inside the folder, such as `.qory/harness`, stops the run with exit 2 and `set
  --home to a folder outside <dir>: …`. A walled run in a folder that is not a repository now
  starts with no `--home`. A run leaves no empty `.qory` in your folder.
- A walled run from a run code stops with exit 2, before the harness is fetched and
  before the run writes its inputs, home or report, when a mount of `wall.mounts` in
  `forager.yaml` or of `--mount`, the checkout or the working folder, both mounted
  writable, is, contains or lies inside `qory` in your cache directory: `~/.cache/qory`
  on Linux, or `$XDG_CACHE_HOME/qory` when that is set, and `~/Library/Caches/qory` on
  macOS. It stops as well when one of them is or contains the harness report of this
  run, `<home>-report.json`, beside the home that `--home` or `harness.home` sets, and
  when the home, mounted read-only, is or contains `qory` in your cache directory. A
  home that lies inside that folder, as the default one does, passes. qory compares each
  path through links, and in any letter case on a disk that ignores case. The line
  starts `remove <path> from --mount: …` or `remove <path> from wall.mounts in
  forager.yaml: …` for a mount, `The checkout <path> …` for the checkout, `The working
  folder <path> …` for the working folder, and `set --home or harness.home to a folder
  that does not contain <path>: …` or `set --home or harness.home to a folder other than
  <path>: …` for the home. Under that folder qory writes the home and the harness report
  of each run with a run key or a run code that has no `--home` or `harness.home`, and a
  report contains the harness's addresses. A run whose `harness_hidden` is false stops
  as well: through that folder, it would read the reports of the runs whose harness is
  hidden.
- A run from Qory Apiary fetches its repositories on this machine, through the run's
  gateway, once the run is open and before the compose, and prints `qory run: fetched
  <owner>/<name> at <commit> in <seconds>s`. Before, `qory run prepare` cloned them inside
  the wall; it now adds the image's copy to the fetched working folder and runs the
  start commands. Each git source of the compose is fetched over https through the same
  gateway into the run's directory, with a line `qory run: fetched <url>#<ref> at <commit>
  in <seconds>s`. No fetch reads this machine's git configuration or credentials. A failed
  fetch stops the run before the agent starts, with exit 1, or 2 for a ref the remote
  does not have and a git source that is not https. Before the fetch, qory stops on a
  working folder whose git configuration has a key git init does not write, such as a
  filter, `remote.origin.proxy` or `http.sslVerify`, or whose `.git` has a link or
  alternates. The lines of the fetch start with `qory run:`, where they started with
  `qory run prepare:`, and each error line starts with its fix.
- The setup of a walled run from Qory Apiary whose run configuration lists
  repositories, which adds a prebuilt image's copy and runs the repository's
  `postCreateCommand` and `postStartCommand`, is one `setup` step of the run's record,
  `prepare`, with its lines and its exit status. It runs in a separate container of the
  run's image, which runs until the run closes, or on a read run until qory removes it
  before the agent starts, unless `wall.setup` is `inside`; outside,
  its lines go to the record alone. Before, it ran in the agent's container before the
  agent, as no step. Outside, the setup container gets the agent's variables, from the
  server's run configuration, `--env`, `wall.env` and the harness's defaults, with the
  agent's deny lists and placeholders; a variable of `wall.env` or `--env` that Forager
  reserves or that is a placeholder fails the run before the setup, with `leave <names>
  out of wall.env and --env, then run again: …` when no harness value sets that name
  too, and with Forager's refusal when one does. Outside, a setup command that exits
  otherwise than 0 fails the run before the agent starts, with `qory run: Fix prepare:
  setup step <n> exited with <status>.` and exit 1. Inside, the session ends with the
  command's exit status, and `qory run` prints `claude exited <status>` and exits with
  it.
  `dev.qory.session.started` contains `setup_commands`, the names of the session's setup
  commands, in place of `preparation`.
- `qory run agent-env` makes the agent's home of a dispatched walled run of Claude Code,
  after the setup, and its error lines start with the fix, such as `qory run agent-env:
  remove /tmp/qory-agent-home from the image and from the setup commands`, then the cause
  on the next line.
- Behind a wall, and for every run through a separate gateway, the gateway reaches the
  gateway's machine and a private network address, such as `10.0.0.5`, only for a host
  that `gateway.egress.allow` of the gateway's `forager.yaml` lists by name, and that the
  run's policy allows. Before, it reached a private network address for any host the
  policy allowed, and the gateway's machine for a host that an allow entry of the policy
  in force named, Qory Apiary's included. It also never reaches the cloud metadata
  addresses outside the link-local range, such as `100.100.100.200` and `fd00:ec2::254`,
  whatever the lists contain. A request it blocks gets `403 Forbidden`, and the record
  has the egress rule `wall:own-address`.
- Every `qory` command first denies core dumps of its process, and debugger attaches by a
  process of the same user. On Linux the process is not dumpable: a process of the same
  user without `CAP_SYS_PTRACE` can neither attach to it nor read its memory or
  environment under `/proc`; root, or a process with `CAP_SYS_PTRACE`, still can. On
  macOS no debugger attaches with ptrace; root, or a debugger that macOS allows to call
  `task_for_pid`, can still read its memory, and a process of the same user can still
  read the environment it started with. On Linux and macOS its core size limit is 0, soft
  and hard, which every program it starts keeps. If a call fails, qory exits with 1
  before the command runs, and the message starts with the fix. On macOS, a qory started
  under a debugger exits at once with status 45.
- A home outside the checkout contains copies, not links, of the files of a module that
  lies in the checkout, so a walled run cannot change them. An edit to such a module
  reaches the home on the next compose; until then `qory harness compose --check` exits
  6. The report marks the module `copied`.
- Compose refuses a Claude Code settings `env` that sets one of 10 model or effort
  variables, such as `ANTHROPIC_MODEL`. It refuses them the same way in the
  configuration's `env`, in `harness.launch.claude.env` and in a module's `env` export.
- Compose refuses a Codex `settings/codex/config.toml` that sets `model_provider`,
  `model_providers`, `projects`, `hooks.state`, `features`, `analytics`, `otel`, `notify`,
  `web_search`, `feedback.enabled`, `check_for_update_on_startup`, `openai_base_url`,
  `chatgpt_base_url`, `responses_api_metadata`, a key of the form
  `experimental_realtime_*_base_url`, `profile`, `profiles`, `cli_auth_credentials_store`,
  `allow_login_shell`, `model_instructions_file`, `experimental_compact_prompt_file`,
  `model_catalog_json`, `js_repl_node_path`, `sqlite_home` or `log_dir`, with ``Remove the
  reserved key from `settings/codex/config.toml`.`` and the next line ``qory reserves
  `<key>`; a Codex run takes no value for it from the harness.`` The key on the second
  line has each control character written as an escape, such as `\n`. A fragment may
  still set the other keys of `hooks`, such as `hooks.Stop`.
- A walled Codex run refuses Codex arguments before `--` that set one of those keys or
  `model_reasoning_effort`, a key under one, or a table above one, such as `-c
  features.shell_snapshot=true` or `--config model_providers={}`, in the forms `--config`,
  `--config=`, `-c`, `-c<key>=<value>` and `-c=<key>=<value>`, with ``Remove the `<flag>`
  flag and its value from the run's Codex arguments.`` and the next line ``In this run,
  qory reserves `<key>`; the run takes no value for it from the arguments.``, where
  `<flag>` is `-c` or `--config` as typed. For a table above a reserved key, such as
  `feedback`, the next line is `` `feedback` is a table that contains `feedback.enabled`,
  which qory reserves in this run. `` The run stops before the agent starts, with exit
  status 1. Forager puts its `--config` flags first, and Codex takes the last one for a
  key. An unwalled run gets Forager's shorter check, in the entry for unwalled Codex runs.
- A walled Codex run refuses `--oss` and `--local-provider` before `--`, with ``Remove
  `<flag>` from the run's Codex arguments.`` and the next line ``A Codex run takes its
  model provider from qory and Forager, not from the arguments.``, and `--profile` in the
  forms `--profile <name>`, `--profile=<name>`, `-p <name>`, `-p<name>` and `-p=<name>`,
  with ``Remove `--profile` from the run's Codex arguments.`` and the next line ``A Codex
  run takes its settings from qory and Forager, not from a profile.`` The run stops before
  the agent starts, with exit status 1. An unwalled run gets Forager's shorter check, in
  the entry for unwalled Codex runs. A run of another runtime is unchanged.
- A walled Codex run refuses `--enable <feature>` and `--disable <feature>` before `--`,
  also as `--enable=<feature>`, for every feature other than `hooks`, `codex_hooks` and
  `unified_exec_tty`, the legacy name `connectors` too: Codex reads them as `--config
  features.<feature>=true` or `false`. The text is ``Remove the `--enable` flag and its
  value from the run's Codex arguments.`` and the next line ``A walled Codex run takes no
  feature from its arguments, `<feature>` included.``, or the same with `--disable`. For
  `hooks`, `codex_hooks` and `unified_exec_tty`, the next line is ``In this run, qory
  reserves `features.<feature>`; the run takes no value for it from the arguments.``
- A walled Codex run refuses `--ignore-user-config` before `--`, with ``Remove
  `--ignore-user-config` from the run's Codex arguments.`` and the next line ``A Codex run
  takes its settings from qory and Forager, not from the arguments.``, and `--search`,
  with ``Remove `--search` from the run's Codex arguments.`` and the next line ``A Codex
  run takes its web search setting from qory and Forager, not from the arguments.``
- A Codex run, walled or not, stops on `--dangerously-bypass-hook-trust` before `--`,
  with ``Remove `--dangerously-bypass-hook-trust` from the run's Codex arguments.`` and
  the next line ``A Codex run takes its hook trust from qory and Forager, not from the
  arguments.`` A walled Codex run stops on `--remote` and `--remote-auth-token-env`, also
  with `=`, with ``Remove `--remote` from the run's Codex arguments.`` and the next line
  ``A Codex run takes its app server from qory and Forager, not from the arguments.``
  (`--remote-auth-token-env` likewise).
- A walled Codex run refuses `--config` keys at `skills` or `cloud.skills`, under one,
  or above one, such as `-c skills.bundled.enabled=true` or `-c cloud={}`, with the
  `--config` line.
- An unwalled Codex run stops before Codex starts, with exit status 1, when a Codex
  argument before `--` sets a key Forager sets for Codex, such as `model_provider` or
  `web_search`, or `model_providers`, `profile`, `profiles`, `responses_api_metadata`,
  `openai_base_url`, `chatgpt_base_url`, `experimental_realtime_*_base_url`, `skills` or
  `cloud.skills`, a key under one or a table above one; when it enables or disables
  `plugins`, `apps` or `connectors`; or when it is `--oss`, `--local-provider`,
  `--profile`, `-p`, `--search`, `--ignore-user-config` or `--remote`. qory prints
  Forager's two lines, such as ``✗ remove the -c that sets model_provider from the
  launch's arguments`` and the next line ``the session sets that setting for Codex, or the
  setting changes where Codex sends its requests`` for `-c model_provider=x`, or
  ``✗ remove the --config pair that sets model_provider from the launch's arguments`` and
  the next line ``the session sets model_provider, and a later pair overrides the session's
  value`` for `--config model_provider=x`. Before, an
  unwalled run passed every argument unchanged.
- A refusal of a walled Codex run's arguments writes each control character of the key
  or feature it repeats as an escape, such as `\n`.
- A walled Codex run on an image with a link at `/etc/codex` stops before Codex starts.
  Docker binds qory's folder at the link's target, so a link to `/var/lib/qory-codex-home`
  would show the writable home there. Forager reads the target of each bind in the image
  before it starts the agent's container and stops the run with ``wall docker: make
  "/etc/codex" a directory or file in the image, not a symbolic link``; the run closes as
  failed and qory run exits with 1. A file or a folder at `/etc/codex` passes.
- The line for an image with no `sh` reads ``the setup of a walled run runs sh from these
  folders``, in place of ``the git session of a walled run``.
- The home of a walled Codex run disables, by name, every skill that no
  `Skill(harness:<name>)` rule in `permissions.allow` of the harness's
  `settings/claude/settings.json` allows: each skill in the home and in the checkout's
  `.codex/skills` and `.agents/skills`, and every skill of the checkout by its path,
  whatever its name. `Skill(harness:*)` allows every skill of the harness. It turns off
  the skills Codex ships with `skills.bundled.enabled = false`, so Codex 0.170.0 installs
  no system skills into the writable home, and a cloud's skills. See the codex entry
  in `contracts/harness/v1/README.md`.
- Compose refuses a Codex `settings/codex/config.toml` or `settings/codex/hooks.json` with
  a hook whose `timeout` or `additionalContextLimit` is negative or fractional, with ``Set
  `<key>` of the `<event>` hook to a whole number of 0 or more.`` and the next line ``The
  hook is in the harness's `settings/codex/<file>`, and Codex ignores the whole file
  otherwise.`` Codex 0.167.2 starts with its defaults when `config.toml` has such a
  number, and drops every hook of a `hooks.json` that has one. A float such as 2.0 counts
  as fractional.
- Compose stops on a Codex `settings/codex/config.toml` or `settings/codex/hooks.json` with
  a hook group or a hook that Codex 0.170.0 cannot decode, such as a `command` hook with no
  `command` text, with ``Fix `hooks.<event>[<group>].hooks[<hook>]` in
  `settings/codex/<file>` of module <name>.`` and the next line ``<cause>, and Codex reads
  no hook of a file with such a hook.`` The group and the hook are numbered in that
  module's file. For a module name too long for the first line, the second line starts
  with ``The file is in module <name>.`` Codex reads no hook of a `hooks.json` with one
  such hook. A walled Codex run makes the same check before it writes the hooks of
  `/etc/codex`.
- Compose refuses a module that ships `files/codex/auth.json`, Codex's login file, with
  ``Remove `files/codex/auth.json` from module <name>.`` and the next line ``A Codex run
  takes its model key from the run, not from a file.``
- Compose refuses a module that ships `files/codex/hooks.json`, `files/codex/.env`,
  `files/codex/environments.toml` or `files/codex/AGENTS.override.md`, with ``Remove
  `files/codex/<path>` from module <name>.`` and the next line ``qory writes it for every
  walled Codex run.`` It refuses a module that ships `files/codex/rules/read-access.rules`
  with ``Remove `files/codex/rules/read-access.rules` from module <name>.`` and the next
  line ``qory writes it for a walled Codex run that only reads.``
- A walled `qory run` given a run key does not start when `--env` or `wall.env` names a
  variable the runtime reads its model key from: `ANTHROPIC_API_KEY`,
  `CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_AUTH_TOKEN` for Claude Code. An unwalled run,
  and a run without a run key, are unchanged.
- `qory access-key enrol` takes an enrolment code that carries the prefix of the kind it
  enrols, such as `qecn_` for a node and `qecg_` for a gateway. A `qec_` code without a
  kind is malformed, and a code made for another kind is refused before anything is made
  or sent.
- `qory access-key enrol` keeps no key the server enrolled for a kind other than the
  code's. It deletes the key from `access-key-secret.new`, keeps nothing, and says to
  revoke the key in Qory Apiary.
- Every qory command that describes an integration, such as `qory run`, `qory gateway`
  and `qory config`, refuses a description past the integration contract's limits, as
  Qory Apiary does: a string or member name over 16384 bytes, an array or object over
  1024 entries, more than 4096 values, nesting deeper than 64 levels, or more than 256
  KiB, and a description that is not valid UTF-8, holds a `\u` escape of a lone
  surrogate or repeats a member.
- Every qory command that describes an integration checks the description against the
  integration contract of the `github.com/qoryai/integrations` commit qory is built with.
  What changes for a description:
  - `vendor`, `egress_hosts`, the `model_provider` role, and the `source` role's `apply`,
    `item_noun`, `collection_noun`, `items`, `comments`, `submissions`, `targets`,
    `guide`, `secrets` and `credential_scope` pass the check.
  - A credential host that starts with `*.` fails the check.
  - A `model_provider` role without the contract's shape fails the check. Before, any
    object passed.
  - A description with no `program_version` and a role other than `model_provider` fails
    the check with `value must be 'model_provider'`, where it failed with `missing
    property 'program_version'`. A data description, with no `program_version`, the one
    role `model_provider` and no `writeOnly` setting, passes the check, and the command
    then ends with an error, because it plays no role qory expands.
  - A settings `$schema` that is not a URI fails the check with `is not valid uri`, where
    qory printed `the settings schema is written in …`.
  - A settings schema whose `$vocabulary` key, `patternProperties` key, `$id`, `$ref`,
    `$dynamicRef` or `pattern` is not valid fails the check, where qory printed `the
    settings schema does not compile`.
  - Each rule of a failed check is cut at 200 characters, with `...` after it.
- `qory run` given a run key starts Claude Code with `--setting-sources user`,
  `--strict-mcp-config`, and the harness's MCP list or an empty one. Behind a wall,
  Claude Code's `CLAUDE_CONFIG_DIR` is an empty folder qory makes after the commands the
  repository's configuration runs, and the run stops when the image has
  `/etc/claude-code`.
- `qory run` given a run key reads no `git` or `env` key of the checkout's `qory.yaml`,
  and no machine key under `harness` such as `model` or `launch`. Behind a wall, its
  Claude Code gets none of the image's values of the variables named `ANTHROPIC_*`,
  `CLAUDE_*`, `QORY_*`, `MCP_*` and `OTEL_*`, of `NODE_OPTIONS`, `NODE_PATH`,
  `LD_PRELOAD`, `LD_AUDIT`, `BASH_ENV` and `ENV`, of the proxy variables, and of
  `SSL_CERT_FILE`, `SSL_CERT_DIR` and `NODE_EXTRA_CA_CERTS`; the values Forager, the wall
  and the server set stay, and so does a value of `ANTHROPIC_*`, `CLAUDE_*`, `QORY_*`,
  `MCP_*` or `OTEL_*` that is the gateway's placeholder. These checks guard against what
  the image and the repository's files leave in place, not against a repository that acts
  against them: the image's programs and the repository's commands run as the agent's user
  in the agent's container. Against a hostile repository, the boundary is the wall: the
  container reaches out only through the gateway, which holds the credentials and starts
  the tools of `gateway.tools` outside it. The run's record is written outside the
  container, and what Forager and the gateway record there, the run's start and end and
  its egress, cannot be changed from inside it; the hook events come from inside, so a
  program left running there can send hook events Claude Code did not make.
- Behind a wall, the runtime's variables that nothing sets for the run are unset in the
  container. Its declared and reserved variables were empty before. The names it denies,
  such as Claude Code's `ANTHROPIC_BASE_URL`, `CLAUDE_CONFIG_DIR`,
  `CLAUDE_CODE_USE_BEDROCK` and `CLAUDE_CODE_SHELL`, kept the image's value before, which
  reached the agent; now they are unset too. The launch starts through a step that qory's
  Linux build, `wall.helper`, runs inside the container, which unsets them first.
- A run without a wall whose policy selects a credential starts. The gateway sets the
  credential's value, and the agent's environment gets only its placeholder. Before,
  such a run was refused. Without a wall, qory and the agent run as the same user, so
  the agent can still read the value from the environment qory started with on macOS, or
  on Linux from the starting environment of the program that started qory, from the
  credential's file, or by running its adapter. It can also read every other credential
  this machine holds. To keep the value out of the agent's reach, run with a wall or
  through a separate gateway.
- qory no longer writes or reads the `stored-secrets` marker beside `forager.yaml`; one
  that is there may stay. Before, while it existed, an unwalled run that contacts no
  server was refused, `server_needs_wall`. On a machine that holds an
  access key, qory still refuses every unwalled run, `key_needs_wall`.
- `wall.ca_env` applies to a run without a wall too. When the run has a credential, its
  variables point the run's programs at `ca-bundle.pem` in the run's directory: this
  machine's authorities and the run's certificate.
- A model key in `gateway.credentials` of forager.yaml has `format`, `endpoint`, `auth`
  and an optional `key_prefixes`, the fields Qory Apiary uses for a model key, in place of
  `hosts`, `paths` and `placeholders`: such as `{env: CLAUDE_CODE_OAUTH_TOKEN, format:
  anthropic-messages, endpoint: https://api.anthropic.com, auth: {scheme: bearer, oauth:
  true}}`. `auth` takes `oauth: true` beside the scheme `bearer`, for an OAuth token. The
  run's runtime gets the key's placeholder in the variable it reads for the format and
  `auth`, and the endpoint as its model endpoint. A credential without `format` whose
  `placeholders` list a variable Claude Code reads its key from, such as
  `CLAUDE_CODE_OAUTH_TOKEN`, stops the run, `run_configuration_invalid`.
- `qory harness compose`, `inspect`, `launch` and `remove`, and `qory run`, work in a
  folder that is not a git working tree when the home is outside the folder, under
  `--home` or `harness.home`. Nothing is written into the folder. With the home inside
  such a folder, they stop with exit 2 and the line `set --home or harness.home to a
  folder outside <folder>, or run git init in <folder>: a home inside a folder needs a
  git working tree there, and <folder> is not one`.
- When a workflow that the stack declares starts an agent role that no module ships or
  provides and the stack does not bind, the compose error shows the role and the
  workflow, such as `agents/demo-author` and `record-demos`, and the fix: add a module
  that fills the role, or drop the workflow. The other failures of the same check follow
  it in the same error. Before, the line showed only the skill and the agent.
- The Codex directory of a home, `codex`, contains the skills as folders and regular
  files copied from the modules, not as links. Each skill is copied within the limits of
  a copy of one module entry, leaves out `.git`, and keeps each file's permission bits
  without write for group and others. A skill edit reaches a Codex run on the
  next compose. Until then `qory harness compose --check` exits 6 and names the changed
  file, such as `codex/skills/review/SKILL.md  changed`.
- A skill with a link to a folder that contains the link, such as `self -> .` or a link
  to the module's folder, stops every compose that includes Codex with `copy <path> for
  the Codex home: the folder contains itself through a link`.
- The copy of `rules` and `agents` into a walled Codex run's home takes at most 10,000
  files, directories and links, 1 GiB in all and 64 MiB a file, and leaves out `.git`.
  Past a limit it fails with ``Ship fewer files in the modules.`` and the next line
  ``codex/<folder> contains more than 10,000 files, directories and links, the most a
  walled Codex run takes.``, ``Ship fewer files in the modules.`` and the next line ``The
  files of codex/<folder> add up to more than 1 GiB, the most a walled Codex run takes.``
  or ``Ship codex/<path> under 64 MiB.`` and the next line ``The file is larger than 64
  MiB, the most a walled Codex run takes for one file.``
- The character rule of the contract schemas is one for a line and one for a text. A line
  has no control character, no U+2028 or U+2029, and no format character (Unicode
  category Cf) except U+200C and U+200D, the joiners that emoji sequences need. A text
  keeps tab, line feed and carriage return as its only control characters and has the same
  other stops. Until this change, the schemas of the questions, acceptance criteria,
  verification, review comments, proposal sources and verdict formats listed the stopped
  characters themselves, and the lists stopped at U+FFFF: U+0600 and a tag character such
  as U+E0041 passed. Each `$defs` `line` and `text` has the pattern of the primitives.
  The check of `qory run verdict` stops the same characters.
  The `point` of a finding in `review-report.schema.json` is a `line` too: a tab, U+200B
  and U+E0041 in a point fail the report format.
- A run with neither a run code nor a run key drops a text of its pull-request output that
  has a character that a text does not have: a control
  character other than tab, line feed and carriage return, U+2028, U+2029, or a Cf character
  other than U+200C and U+200D, such as U+200B or the tag character U+E0041. It prints
  `Remove the character U+200B at character 4 of the description. qory dropped the
  text.`
- The step leaves out each `draft_title` line of a submit program whose title has a control
  or format character other than U+200C and U+200D, or only spaces, U+200C and U+200D. It
  lists the line as a line that qory cannot use, with the cause `the title has a control or
  format character, or only spaces, U+200C and U+200D`, and the draft is `program-failed` as
  for any draft line that qory leaves out.
- A stack, a stage name or a workflow in a `process.yaml` that has U+200B, U+2028, U+2029
  or another character that a line does not have is stopped, with the fix `Set stack in
  process.yaml to one line of text.` and the cause `The value has the character U+200B,
  which a line of text does not have.` Until this change, only the control characters were
  stopped.
- The patterns of the primitives write the characters above U+FFFF, such as the tag
  characters, as surrogate pairs. YAML reads no surrogate pair, so in a `process.yaml`
  write each pair as `\UXXXXXXXX` in a double-quoted string, such as `\U000E0041`, when you
  paste a schema of `contracts/harness/v1/` into a `json_schema`.
- The patterns of the contract schemas and of the primitives write the control characters
  as the regex escapes `\x00-\x1f` and `\x7f-\x9f`. A pattern written with
  the JSON escape `\u0000` decodes to a raw control character, and a reader fails on a
  file that has one. The patterns accept and stop the same characters as before. A test
  fails when a pattern of a contract schema has a raw control character.
- Each git that qory runs on your machine has `GIT_ALLOW_PROTOCOL` set to a protocol name
  that no remote uses, so it reaches no remote. qory's `git fetch`, `git clone`, `git push`
  and `git ls-remote`, and the gits of `qory worktree add` and `qory worktree remove` that
  fetch a missing object, are the exceptions: they use the protocols that your git
  configuration allows. Each git but these exceptions also starts no automatic maintenance
  or garbage collection. Every git of qory but those of `qory worktree` that fetch a missing
  object has `GIT_NO_LAZY_FETCH=1`, so on a git that reads the variable, 2.45.0 or later or
  one of the security releases of 2024-05-14, 2.39.4, 2.40.2, 2.41.1, 2.42.2, 2.43.4 and
  2.44.1, it fetches no object that a partial clone left out.
- `qory worktree add` and `qory worktree remove` fetch an object that a partial clone left
  out from the clone's promisor remote, as git does when you run it there, in the gits that
  read one: the checkout of the worktree, `git status`, `git reset --hard`, `git rebase`,
  `git merge --ff-only`, the patch match of `git log --cherry-mark`, and the check that a
  base is a commit. Each other git of the two commands fetches no object.
- These stops print line 1 with at most 100 characters, and the rest on the lines after it: a
  version that was not stored after a push, whose line 1 is `The version of the artifact <type>
  was not stored.` and whose line 2 has the pushed branch; a version whose store had no
  response after a push; and, with the fix first, documents of a run code that do not pass
  qory's checks, whose line 1 is `update qory, or ask an instance admin of Qory Apiary:`; and
  an artifact index with a type or a name that is not valid, whose line 1 is `Check the
  artifact index of this run.`. The first line of a walled run from a run code whose qory and
  wall user are not one ordinary user stays its cause and ends `so the run stopped; the code is
  used`.
- `process.schema.json` requires a `description` in each track of `process.tracks` of a
  `process.yaml`: one line of at most 80 characters. A track may have a `hint`, one line of
  at most 300 characters, and takes no other keys.
- `qory run pool` sends the image of `wall.prebuild_image` in each claim, so Qory Apiary
  builds again a target's image that another prebuild image built. It exits 2 before its
  first claim when that image is not pinned by its digest.
- A run whose documents have `access: read` starts at the head of the target's default
  branch, and its fetch step is `fetch <repository> at its default branch`. Before, it
  started at the last commit of the work item's branch, which can be behind the default
  branch. A run of a work item taken in from a person's change request still reads that
  change request.
- A run whose documents set `shared_run` and have `access: write` merges the target's default
  branch into its work branch before its first session, and pushes the merge commit, also when
  its workflow is declared `write-no-push`. So Verify checks the merged commit. Before, only a
  run whose workflow is declared `write` merged it.

### Fixed

- The fix for a collision points to the file that lists the modules, such as `qory.yaml`.
  Before, it said `qory-stack.yaml` for every stack with no base.
- A review session on Codex reads its `inputs.json` and `outputs.json`, the start artifacts, the
  notes of the enrich hooks and the records of the start hooks. Before, qory refused these files,
  so the reviewers wrote no report and the run ended `harness_invalid`.
- A limited session on Codex can read a line of more than 24 KB to its end, such as a long
  `inputs.json`: `read_file` takes `start_character`. Before, the rest of the line was unreadable.
- On Codex, the session that writes the locked checks finds the further repositories of its work
  item. Before, qory refused the harness's `find` for them.
- A fetch of a harness starts no maintenance of git in the background, which could run on
  after qory ended.
- When a hook or a git session of a walled run is stopped while Docker still makes its container,
  qory waits for the container and removes it. Before, the container stayed, never started.
- When a session of a workflow with no `plan` commits only a moved submodule with
  `ignore = all`, qory pushes nothing and the run ends `push_scope_refused`, as for any other
  submodule. Before, qory pushed the commit.
- With a gateway on the same machine, a review sometimes did not start after a full suite that
  passed: `The run has no suite result for the pushed commit`. qory now reads the suite's output
  only once the gateway has all of it.
- A run from a run code, and an agent hook, start Codex with `--skip-git-repo-check`. A
  working folder that is no git repository, such as that of a workflow with no target,
  stopped Codex as it started: `Not inside a trusted directory and --skip-git-repo-check
  was not specified.` The folder stays untrusted.
- A walled run starts `codex exec` with `--config approval_policy="never"`. Codex since
  0.174.0 refused each patch, and each command that no rule allows, of the agent and of its
  subagents: it asks a person before each in an untrusted folder, and `codex exec` has nobody
  to ask. The harness's hooks and a read run's denied commands still stop a command.
- Before the first session of a run whose sessions push nothing, qory pushed a merge with
  conflict markers when the base merged into one folder and conflicted in another. It now pushes
  neither.
- When signal KILL stops the app during the checks before Verify, the line now says `Check how
  much memory the app uses, or give the run more: signal KILL stopped it during the checks.`
  Before, it said `Fix the app: signal KILL stopped it during the checks.`, although Docker
  does not report each time an app runs out of memory.
- `qory worktree add` writes the entries of `worktree.link` and `worktree.copy` inside the
  worktree only. An entry under a link that leads out of it has the row `refused`.
- `qory apiary` and `qory access-key enrol` now write out the hidden characters of an
  error from the connection. Before, a name in the server's certificate could clear the
  screen and show other text.
- A run now goes on when its gateway restarts between two sessions, as in an update.
  Before, such a restart could end the run.
- After a return that changed no code, the review can record `passed` again without
  starting its reviewers, also when a demo's verdict came after the review's. Before, all
  reviewers started again. This needs a Qory Apiary that returns `verdicts` with the work item.
- `qory run` with no wall starts on a Mac: it installs the Mac build of Claude Code or
  Codex from npm, with the same checks of npm's checksum and signature. Before, it
  installed the Linux build, which a Mac cannot start. A walled run on a Mac still
  installs the Linux build for its container. The Mac build is in
  `<runtimes>/<runtime>_darwin_<arch>/<version>/`, apart from the Linux build. With
  `pool.registry` set, a run with no wall on a Mac installs from npm too, since the
  registry's runtime cache has the Linux builds alone.
- A run that Qory Apiary started shows only the cause when it stops at its compose, at a
  version of the locked checks that is missing or that qory cannot read, or at a work item
  whose stage has no round. So does one whose host proxy or stack proxy did not open, and
  each stop whose fix was to take the work item in again: at the fetch, the environment build,
  the push checks, the run's image, the setup, the steps before the session, a later session,
  the push step or a review. Before, the line on the run page started with a fix. A run that
  you start still prints the fix.
- The submit step of a local run that cannot read the paths of a commit now says `Start the
  run again`. Before, it said to take the work item in again.
- Causes that a fix line had to explain, such as `It is a group role.` or `The list is
  empty.`, now name the key, module or file.
- A run that stops on a mistake in its harness now closes `harness_invalid`. So does one
  that stops at a git source of the harness when the source's host or the run's stack proxy
  returned an error that a new try does not change, except a 407, or when the repository has
  no such ref or folder, and a run whose work item has no locked checks for the approved
  criteria. Before, each closed `no_session`.
- A run whose step before the session, install or image resolver was stopped for disk space
  now closes with `step_out_of_disk`. Before, it closed `no_session`.
- The log of a failed step no longer ends with `; the code is used`.
- The session that writes the locked checks may run `<versions> copy questions <N>`. No rule
  allowed it, so its agent copied `questions.json` by hand, and a long file could lose
  questions.
- `index.json` of `qory artifact pull` and of a session's start artifacts has one line for each
  artifact and one for each version, so an agent can search it and read a part of it. Before,
  it was one line.
- A `qory` command with many requests to a run's gateway, such as `qory artifact pull` of a
  work item with many files, now waits between them and stays below the gateway's limit.
  Before, the gateway refused some of them, and the run's record had each refusal.
- An agent of a walled Claude Code session that only reads the checkout can read the long tool
  results that Claude Code saves as files. Before, Claude Code refused them, and the agent
  had to run the command again in parts.
- `qory run --run-code-file` now goes on when Qory Apiary is away for a moment, as in an
  update: it sends the run code again for up to 15 minutes, and one line says so. Before, one
  504 of the gateway ended the run. Each request now has a newer timestamp: before, the one
  repeat after a lost answer had the same one, and Qory Apiary returned 401 to it.
- A git fetch through a run's proxy that fails for a moment, as when the gateway restarts,
  no longer ends the run: qory runs it again for up to 2 minutes, and one line says so. The
  same goes for the install of the runtime when its download is cut, and for the read of the
  work item's findings, which stopped after 5 tries.
- The start of a run no longer ends when Qory Apiary, a separate gateway or the image's
  registry is away for a moment: the requests for the run's secrets, for the gateway's
  description of itself and for the image's manifest and pull token are sent again for up to
  2 minutes. A registry host name that does not resolve now fails after those 2 minutes.
- An app that exits before its port opens gives the line with its exit status. Before, the
  line could be `docker exec --user: exit status 137`.
- A run that Qory Apiary starts to continue a review, such as one that stopped at the limit
  of its model key, starts that session as a review again, with `qory.review_session`, and
  after Verify with the results of the locked checks. Before, the session was a plain
  read session, the review ended with no verdict, and the next session that writes stopped
  the run.
- A reviewer that leaves no valid report in a review, after Build or after Verify, now ends
  the run `harness_invalid`. When the reviewer's agent is from a module of the Qory harness,
  Qory Apiary pauses the work item. Before, qory raised the finding `report-<role>`, and the work
  item went back to Build, which had nothing to repair.
- A locked check may name the base commit that the work branch had when the checks were
  locked: each step's clone has that commit too. Before, once qory had merged a newer base,
  the clone had the newer base commit alone, and the check failed with `unknown revision`.
- The finding of a failed demo now has the scenario's title, as the Verify page shows it:
  `Demo "Read the new hours" failed.` Before, it had the scenario's id, such as `scenario-3`.
- The finding of a locked check that did not succeed now has the criterion: `A check of AC-2
  failed with exit status 1.` Before, it had the id of the check's step, such as `ac-2-1`.
- A run whose step manifest has `inputs` now runs its locked checks. Before, the container of
  the first check was refused with `mount_contains_forager_files`, and the run ended with no
  session.
- After a run from Qory Apiary stops on a fault of the harness, or on a full suite that
  could not run, qory now pushes the run's commits, with the same checks as after a time
  limit. The run still ends `harness_invalid` and stores no output. Before, qory pushed
  nothing, and the work was lost with the machine.
- A locked check can now read the commit that the work item's branch was cut from, and its
  files, in both passes. Before, git in the check failed with `unknown revision`.
- A locked check that exits with a status other than 0 in a pass whose app started now runs
  once more on the same app, and the second result counts. Before, a first request that the
  new app was slow to answer failed the check, and the criterion was not met.
- When the check for keys refuses a commit, qory now pushes the commits before it. Before, it
  pushed none, and the session's finished work stayed on the machine.
- A run on a work branch now has every commit of the branch since its base. Before, it had
  only the newest one, and a check read an approved commit of the branch as off the branch.
- A run whose stage has no round limit, such as a stage with no loop, now starts its
  reviews and records its findings. Before, the review stopped.
- A run keeps its inputs, step clones and review copies in `<cache>/qory/tmp`, not in the
  system's temporary folder, which is in memory on some systems, such as Ubuntu 26.04: a
  step's install could fill it, and the step stopped.
- Each `RUN` step of the target's image build now trusts the run's authority when the
  build's container already trusts it. Before, the step's bundle left it out, and its
  fetches through the run's proxy failed TLS.
- A read of the run API, such as `qory artifact pull` or `qory work-item show`, that
  cannot reach the gateway is sent again every 10 seconds for at most 60 seconds. A read
  that gets 503 `unavailable` is sent once more after 10 seconds. While the gateway or
  Qory Apiary is unavailable, a read fails after at most 150 seconds. Before, a restart of
  Qory Apiary or the gateway failed the read at once. A push or a verdict is still sent
  once.
- A read of the run API that gets 429 waits for the answer's `Retry-After`, or 1 second
  with none, and is sent again, for at most 150 seconds. Before, the read failed at once,
  and a run with more than ten files in its start artifacts could stop with
  `run_api_failed` before the agent started.
- A run that stops on one of qory run's own lines before a session joins, such as a run of a
  work item with no version for its steps, now records the stop as a failed step of kind
  `host`, `start session <n>`, whose log has those lines. Before, the lines went to
  stderr alone, and the run's record showed `no_session` with no cause.
- A push of a lock whose folder the check refuses, such as one with a hard link under
  `.qory`, now gets 422 `push_check_failed` with the check's line. Before, it got 503
  `push_check_unavailable` and the agent pushed again unchanged.
- A run that changes nothing on a branch an earlier run pushed now stores the outputs qory
  fills from the push.
- The gateway now reports a run that it refuses as it starts to Qory Apiary, with the
  refusal's code, such as `credential_conflict` when two credentials claim the same host
  and path.
- The session that writes the locked checks may run `git stash push --include-untracked
  -- ':/' ':!/[.]qory/*'`, in the checkout and in each change request folder. This stash
  keeps every file of `.qory` out, tracked or not, whether git ignores `/.qory` or not.
  Before, only the stash with `':!/.qory'` was allowed, and where git ignores `/.qory` it
  exits 1 and leaves the changes in place.
- The session that writes the locked checks may run `qory artifact pull <type> --version
  <N>`, as the checks script asks when the store lacks a version.
  Before, Claude Code denied it, and the run stopped.
- After the compose that `qory run` prints when it stops at a path in the way (exit 4),
  the next `qory run` goes through. A run with no wall, no run key and no `--home` writes no
  links when `harness.links` is unset and the last compose at `.qory/harness` wrote none,
  until a plain `qory harness compose` writes them. Before, the run wrote the links again
  and stopped at the same path. A walled run's line that points to `--wall none` then
  starts with `run qory harness compose, then`.
- When `qory harness compose` or `qory run` stops at a path in the way (exit 4), the
  compose it prints has the `--runtime`, `--model`, `--effort` and each `--tier` and
  `--tier-effort` you gave, and for `qory harness compose` the `--home` too; for
  `qory run`, `--runtime` is the runtime you run. Before, it had only `-f`, so running it
  composed for the stack's runtime.
- The line of a review whose copy leaves out one link or submodule reads `leaves out 1
  link or submodule of the commit`. Before, it read `1 links and submodules`.
- A `process.yaml` with a key written twice in one object, or a YAML merge key `<<`, is
  refused: `Remove the key that is written twice.` or `Write the keys out in full in place
  of the YAML merge key.`. Before, qory read the first of two keys and did not follow a
  merge key, while a check against process.schema.json reads the last key and the merged
  ones, so a stage's `id`, `name` or `workflow` could escape qory's checks.
- A refusal of a `process.yaml` value whose YAML tag does not fit its text, such as
  `!!int abc`, shows the value as written: `"abc"`. Before, it called `!!int abc` and
  `!!float abc` a number and `!!null abc` null, and it called a `process`, `schema`,
  `processes` or `stages` written `!!null abc` missing. For a workflow, a process's name,
  an output's type and each stage and process id, the cause says that YAML reads the value
  as a value that is not a string, as it does for a schema or audience whose text alone is
  right.
- A `process.yaml` whose `schema` has a YAML tag other than `!!str`, such as
  `schema: !!int qory.process/v1`, is refused. Before, qory read it as the schema.
- An output that fails its push check, or its schema after the push, now closes the run
  with the end code `outputs_invalid` and the output's type in `outputs`. Before, the run
  closed `failed` with no end code, and Qory Apiary showed no reason.
- The lines that give a run's or a step's time limit show it in minutes, as the setup's
  limit line does: `15 minutes`, not `15m0s`. These are the lines of a run at its time
  limit, of steps that used the whole limit, of a cut push step, of the return of a walled
  run's work, and of a submit program past its limit. A limit of one minute reads
  `1 minute`, not `1 minutes`.
- A read run on Claude Code sets `disableAutoMode` and
  `permissions.disableBypassPermissionsMode` to `disable`, as a review session does, so no
  mode of the session runs a tool that no rule allows. Before, the auto and
  `bypassPermissions` modes stayed open to the session.
- The read-only parts of a walled Codex run's home get modes 0755 for folders, and 0644
  or 0755 for files, whatever qory's umask. Before, under umask 077, most of them were
  0700 or 0600.
- A session that made no commit no longer ends the after step failed when the full suite is
  red on qory's merge of the base. qory prints `The checks ran on the merge of <base>, because
  the session made no commit: some failed.` and still counts the suite red for the verdict,
  the findings and the review.
- A walled session on Claude Code that may write now reads outside its working folders
  without approval: qory sets `permissions.blockReadsOutsideWorkingDirectories` to `false`
  there. Before, a module that set it to `true` made Claude Code ask before such a read and
  before a command it cannot parse, such as `node -e`, and a run with no one to answer was
  denied. A read run keeps the setting.
- The image build's commands get the variables the harness's modules set, such as pnpm's
  store. Before, pnpm in the run stopped on a store mismatch. Rebuild images built before.
- The refusal of a branch that moved offers to delete the branch only when the next run
  creates it again. Before, it offered that also for a work item with pushed commits, whose
  next run then stopped on the missing branch.
- The session that writes the locked checks may run `<versions> time <type> <N>` for a locked
  type, and `<versions> time`. No rule allowed them, so the run could not take the time of
  the lock it pushed.
- A run of a work item with pushed commits and no version starts at the newest pushed commit,
  also after main moved past it, and merges main in before the first session. Before, it
  started at main's head, and its push failed with `push_head_changed`.
- The session that writes the locked checks may run `<checks> end <folder>/ --inputs
  <inputs>`, which moves its `fault.json` to the outbox. No rule allowed it, so a run whose
  checks script was refused ended as an escalate and not as a fault of Qory.
- The session that writes the locked checks may run `<checks> starts` with any limit. The
  rule allowed only 3, so the start of the check reviewer was refused when the harness
  passed 2.
- In a run from Qory Apiary, a red full suite whose command exited with 126 or 127, a
  command that could not run or was not found, no longer sends the member to the
  Connections tab. Its gateway keeps the refused connections, so every red suite did.
- A run from Qory Apiary no longer runs the full suite again on a commit it already tested.
  Its gateway records the run's events elsewhere, so the run's folder has no `events.jsonl`,
  and qory read no tested commit. qory now reads the after step's lines from the session's
  own record, `session.jsonl`, when `events.jsonl` is missing.
- The session that writes the locked checks has its grep of files allowed with the harness
  home's path typed out. The rule contained `$QORY_HARNESS_HOME`, which Claude Code 2.1.346
  denies in don't-ask mode, so the grep did not run.
- The session that writes the locked checks may run `<checks> diff --from <commit>
  --uncommitted`. No rule allowed it.
- A run that starts from an approved version, such as one at Verify or Release, starts at the
  newest commit on top of it that a run nobody cancelled pushed, whatever that run's stage.
  Before, it left out the commit of an update from the base, so its push failed with
  `push_head_changed`.
- A verification counts only for the version of the acceptance criteria that the run
  reads, the one the lock is pinned to. A verification now has the required member
  `criteria_version`, the version of the criteria that Verify checked. An earlier round's
  verification of the same commit on older criteria raises the blocking finding `Verify
  stored no verification of the newest acceptance criteria.` It counted before, so a work
  item could pass unverified on newer criteria. Criteria that qory cannot read raise the
  blocking finding `The acceptance criteria could not be read.` See
  [A review after Verify](docs/run-reviews.md#a-review-after-verify).
- A criterion of those acceptance criteria that a verification leaves out raises the
  blocking finding `<ID> was not verified.`, such as `AC-1 was not verified.` A
  verification that left a criterion out could pass. The finding of a criterion that the
  criteria no longer have, or have removed, closes; it stayed open.
- A review session that records a verdict and leaves no report gets its round: its
  findings, such as those of the verification and the locked checks, are raised and
  closed. qory posted nothing for it, so findings that no longer held stayed open.
- A full suite whose own command writes `skipped` to the suite's status no longer counts as
  skipped: qory posts `escalate` with the point `The agents' tests changed the full suite's
  result, so Qory can't trust it.` and the fix `Run another round to have them fix it.` See
  [The full suite](docs/run-checks.md#the-full-suite).
- The session that writes the locked checks can now check its reports and points and
  escalate when its checkout keeps the artifact files in `.qory/artifacts`. Its rules
  allowed these commands only on files in `/tmp/qory-artifacts`.
- The session that writes the locked checks can now record `changes-requested`, with
  `/qory/qory run verdict changes-requested --points <folder>/points.json`. Its rules
  allowed only `passed` and `escalate`.
- The session that writes the locked checks now allows `ls -a`, `find … -name …` and
  `grep -r`, so its agent can list and search files with the shell; `grep -r` skips the
  files that the harness lists as secret, such as `.env`.
- A session in the image that its run built, or in one that the run's policy names by a
  reference, now finds its outbox and its repositories. The wall shows the checkout at
  `/workspace` there, and `inputs.json` has `qory.outbox` and the paths of
  `qory.start_commits` below `/workspace`, in the inputs folder and in the composed home.
  Before, both had the paths on the machine, which do not exist inside the wall: the
  harness's commands that read the start commits exited 3, and the outputs and the build
  report that the session wrote never reached qory. The push checks still read the paths
  on the machine.
- A walled session on Claude Code that may write no longer asks approval for its edits and
  commands. In a run with no one to answer, such as a run from a run code, Claude Code
  refused every `Write` and `Edit` and every command that no allow rule names, such as
  `touch` or `git commit`. qory now sets `permissions.defaultMode` to `bypassPermissions`
  in the settings of every walled session that writes, also when a person is at its
  terminal, removes `permissions.disableBypassPermissionsMode` there, and sets
  `disableAllHooks` to `false`. The wall, the deny rules and the PreToolUse hooks are the
  limit. The harness home stays read-only, except in a session with a Docker daemon, where
  a read-only mount protects nothing from the agent. An image that the run builds has no
  nested Docker. A read run, a review session and the session that writes the locked
  checks keep `dontAsk` and their rules, and a run with no wall is unchanged.
- A run that builds its target's image no longer shares an environment image built from a
  development container configuration that changed after Qory Apiary read it. When the
  configuration at the fetched commit is not `build.environment_ref`, the build pushes
  nothing to `build.environment_destination`, does not start from
  `build.environment_image`, and reports no environment image. The fetch step's log says
  `no action needed: the target's development container configuration changed after Qory
  Apiary read it, so this build shares no environment image with other builds`. The build
  shares none either when the environment image is built from a file outside the folder
  `.devcontainer` or the file `.devcontainer.json` that `build.environment_ref` is the id
  of, such as a build context of `..` or a `.devcontainer.json` beside a `.devcontainer`
  folder that has no `devcontainer.json`. The line is then `keep devcontainer.json, its
  Dockerfile, build context and local features in .devcontainer/ to share the environment
  image with other builds: this build reads files outside .devcontainer/, so it shares
  none`. It shares none either when the files on disk after the checkout are not that
  object, through `.gitattributes`, a submodule, an empty folder, a link out of
  `.devcontainer/` or names that differ only in case. The line is then `remove the
  .gitattributes rules, submodules and outward links that change .devcontainer/ or
  .devcontainer.json on checkout to share the environment image with other builds: the
  checked-out files differ from the commit, so this build shares none`. A
  `build.environment_ref` that is not a git object id shares none, with no line. A build
  that shares no environment image prints neither `build: kept the environment image as …`
  nor `build: kept no separate environment image, …`.

- Behind a wall, each `RUN` step of a run's build trusts the run's certificates: a
  feature's install script or a Dockerfile's `RUN` that fetched over HTTPS from a host
  the run holds a credential for failed with curl's exit 60. Each step gets the base
  image's authorities and the run's as a secret mount at `/run/qory/ca.pem`, and
  `SSL_CERT_FILE`, `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`,
  `CURL_CA_BUNDLE`, `AWS_CA_BUNDLE` and the variables that `wall.ca_env` and
  `wall.ca_trust` list set to it, for that step only; nothing stays in the image.
  `apt-get` over `https`, GnuTLS `wget` and Java do not read these variables. Each `RUN`
  step's cache key changes once. New lines:
  - `build: raise the syntax line of <Dockerfile> to docker/dockerfile:1 or later: the
    build gives each RUN step the run's certificates through a secret mount, which
    <frontend> does not have`, for a frontend pinned before 1.2;
  - `build: keep RUN keywords on one line and heredocs as <<NAME: qory could not mount
    the run's certificates`, and one line for each other build qory cannot mount;
  - `build: remove the ENV lines that set <names> to a path under /run/qory/: that
    folder exists only during a RUN step; the image is removed`;
  - `build: start each build.cacheFrom entry with an image or type=registry, not with
    -, in <config>`, with or without a wall.
- Behind a wall, `whoami`, `git`, `ssh` and Node's `os.userInfo()` work in an image whose
  `/etc/passwd` has no line for the wall's user: when `wall.user` is `<uid>:<gid>`, the
  agent's container, the setup container and the step containers find that user and
  group under the name `qory`.
- When the runtime install fails, the compose step's log ends with the error, and the step
  ends `failed`. When the run's gateway returned 403 to the install, the error ends with
  the gateway's line, such as `qory: egress to registry.example:443 denied by the gateway:
  ...`. Until this fix, the run's record showed no session and an empty log.
- When `qory harness compose` stops with exit 4 at a path that qory did not write, the
  refusal now starts with the compose that keeps the path as it is: `To keep <path> as it
  is, compose with no links in the checkout: qory harness compose --no-links`. That compose
  also removes the links the stopped compose wrote. The refusal ends with `To keep it on
  every compose, set harness.links: none in <file>.`, where the file is the checkout's
  `qory.yaml`, or your `~/.config/qory/qory.yaml` under `extends`. When a file sets
  `harness.links`, it ends with `To keep it on every compose, change harness.links:
  checkout to harness.links: none in <file>.` with that file. The refusal no longer prints
  a `--force` command. Before, it told you to commit or stash your changes and then run
  `--force`, which deletes the committed files from the working tree. For a tracked path
  with no changes it now says `--force would delete it and write a link in its place.` and
  that `git status` lists it as changed until `git checkout -- <path>` restores it. See
  docs/harness.md.
- A run whose step manifest has a `put_back.base`, such as Verify's second run, now has
  the history from each checkout's head down to each `put_back.base` commit, and in the
  run's repository down to the lock document's `commit`. Before, every checkout had its
  head commit alone, so the checks' `git merge-base --is-ancestor` failed. qory fetches it
  before the setup, 100 generations at a time and at most 2000 commits deep below a head.
  A commit not among them stops the run with `qory run: The commit of a version of an artifact
  is not in the history that qory fetched.`, then `Version <n> of <artifact>, which the
  workflow <pushed_by> pushed, was written at commit <id> of <path>. That commit is not among
  the 2000 commits below commit <head>`. See "The steps before the session" in docs/run-checks.md.
- A walled run that holds the lock of its home, with `--home` or `harness.home`, now writes its
  id to `<home>.run` beside the lock file and removes the file when it ends. After `qory
  run` is killed, the next `qory run` of that home, walled or not, removes the containers
  and networks that the killed run left, and prints `qory run: removed <n> containers and
  networks that the earlier run <run-id> left`. It removes them with the wall of that next
  run, else with `wall` in `forager.yaml`; a run with neither keeps the file for a later
  run. A removal that fails is printed with the label to look for and does not stop the
  run. While another run with that id is running, nothing is removed.
  A run with a home for that run alone writes no such file. See "What `qory run` does" in
  docs/run.md.
- A push that replaces a cancelled run's head no longer drops a commit of a run that nobody
  cancelled when that commit is on a side branch that the head merged. The push stops with
  `push_head_changed` instead, as it does for such a commit above the start commit.
- The push step no longer stops when the agent committed a file named with the full id of
  the commit the run started at.
- A gitlink that the agent committed in `.qory` no longer stays in the branch. qory's commit
  takes it out, as it does for a file there, so later runs of the work item no longer stop.
- A link that the agent left to a repository is committed as a link. qory no longer reads
  through it, takes it for a repository and leaves it out with a line. A link that took the
  place of the folder of a gitlink stays out with no line, and the commit keeps the gitlink.
- The push step's git now records a change of a file's mode whatever `.git/config` sets for
  `core.filemode`, as the restore of a hook's changes does. It sets `core.ignorecase` as the
  disk needs it, whatever `.git/config` sets: a file renamed in letter case alone has its new
  name in the commit on a disk that tells cases apart. On a disk that ignores case, the
  commit keeps the file by its name in the branch, and a gitlink whose folder the disk spells
  in another letter case gets one `have the agent leave plain files in <folder>` line.
- A scope check whose `inputs.json` has no entry of `qory.start_commits` for the checked
  repository no longer stops on it. The check's copy of the inputs gets that entry, with the
  path `/qory-push-check/artifacts` and the session's start commit.
- `qory harness compose --dry-run` builds the harness in a temporary folder, as `--check`
  does, and removes the folder after. A module that a compose refuses, such as an agent
  file whose frontmatter is not closed, now stops the dry run with the same line, and so
  does a link or a file where the home goes. The dry run's Env table lists the variables
  of every runtime that the home will hold, as the compose's report does. Until now a dry
  run passed what a compose refused. It still takes no hold on the home and writes nothing
  to the checkout or the home. So it does not show what stops a compose at those steps,
  such as a file where a link would go or a run that uses the home.
- `qory harness remove --runtime <name>` removes `inputs.json` and `outputs.json` from the
  home when other runtimes stay composed, as `qory harness remove` does with the whole
  home. A copy that a run left there, such as a run that was killed, made `qory harness
  compose --check` report `inputs.json  extra` or `outputs.json  extra` and exit 6 until
  the next compose. A folder at either path stops the remove before it removes anything,
  with exit 4:
  `Remove the folder <path>, then run the command again.`
- Session 1 of a run from a run code checks its hooks' programs in the commit that every
  session reads them from, `target_version`, or the commit its fetch checked out when the
  run has none, and its stop line has that commit.
- `inputs.json` of a run from Qory Apiary, in the inputs folder and in the composed home,
  has each hidden character of the run's inputs written as `<U+XXXX>`, such as
  `Fix <U+202E>the cart`. The member `qory` is as qory writes it, and a push check's copy
  has the inputs as they came. Before this change the agent read the raw characters.
- The lines of the run API's errors that the commands print, and the file name in the errors
  of `qory artifact pull`, have each hidden character written as `<U+XXXX>`. That covers
  the refusal of `qory artifact push --withdraw` too. A pulled file that is not valid
  UTF-8, or that has a NUL byte, stays as it is, as docs/run-work-item.md, §Hidden characters, says.
- A push check's findings lose their format characters other than U+200C and U+200D, and
  U+2028 and U+2029, as they lost their control characters. A character such as U+202E
  showed a name in a finding reversed.
- The finding `suite` masks the point and the proof before it cuts them to 500 and 4,000
  characters. It cut first, so a cut that fell inside a secret or a signed URL left a part
  of it that the masker did not match.
- The push step commits a tracked folder that the agent turned into a file or a link. Until
  now, such a change that the agent did not commit failed the step.
- The push step commits a tracked file that the agent turned into a folder with a repository
  inside: the commit has the deletion of the file and the other files of the folder, and
  leaves out the repository, and the step prints a line for it. Until now, such a change
  that the agent did not commit failed the step.
- The push step leaves out each file in a folder with a `.git` entry, and the commit has
  what `HEAD` has at the folder's path. This covers a `.git` that git does not read as a
  repository, such as a `.git` file with no `gitdir:` line or an empty `.git` folder, and a
  tracked folder that became a repository. Until now, the step committed the files of such
  a folder, also when it printed that it left the folder out of the commit.
- The push step commits the change or the deletion of a tracked file below a folder that git
  ignores. Until now, git add stopped the step on such a file, and nothing was pushed.
- A harness home has the same modes whatever the umask is. Every folder in the home is 0755
  and every file 0644, or 0755 when its owner may run it. qory sets modes inside the home
  only, and leaves the folders above it as they are. In the previous release, a home composed
  under umask 077 was 0700 and 0600.
- A compose error that has a short form for a long first line switches to it when the
  first line has more than 98 characters. The line that qory prints has the 2 characters
  of `✗ ` before it, so a line of 99 or 100 characters printed at 101 or 102. This covers
  the errors for a duplicate scope check, a plan with no scope check, and a member of a
  role group that is not shipped, left out or lacks a part of its contract.
- A push check's container runs under the `runtime` that `wall.images` sets for the
  wall's default image, such as `runsc` (gVisor). Until now, it ran under the engine's
  default runtime.
- A Copilot CLI session gets the harness's hooks in a repository that commits
  `.github/hooks/hooks.json`. qory links `settings/copilot/hooks.json` as
  `.github/hooks/qory-hooks.json`, and Copilot CLI runs the hooks of both files. Until
  now, qory wrote no link at `.github/hooks/hooks.json` when the repository had a file
  there, and the session ran with no harness hooks.
- In the `agent` image, Claude Code's Read of chosen pages of a PDF works: the image
  contains poppler's `pdftoppm`. Until now, it failed with `pdftoppm is not installed`.
- In a dispatched walled run of Claude Code from Qory Apiary, the agent's `qory
  work-item show`, `qory artifact pull`, `qory artifact push` and `qory run verdict`
  reach the run API at `QORY_RUN_API`. Until now, `qory run agent-env` removed the
  variable before the agent started, so `pull` printed `Nothing pulled: outside a Qory
  Apiary run, …`, `qory work-item show` exited 3, and a verdict stayed in the container.
- A run from a run code mounts its inputs from a `qory-inputs-` folder, so the wall no
  longer stops the run as it mounts a folder that Forager reserves for its record
  sockets.
- A git base whose `qory-stack.yaml`, or whose repository's `qory.yaml`, is a link that
  leads outside its clone stops the compose with exit 2, as `extends <url>#<ref>:<path>:
  qory-stack.yaml links outside the repository` or `extends <url>#<ref>:<path>: qory.yaml
  at the root of its repository links outside the repository`, and so does a git source
  whose repository's `qory.yaml`, which lists the export the source selects, is such a
  link: `qory.yaml in <url> at <ref> links outside the repository`. Until now, qory read
  the file the link leads to, which could be any file on the machine.
- A stack by reference and each git module that the compose of a run from Qory
  Apiary fetches go through the run's stack proxy, under its rules. Until now, the
  configuration of a git repository in a source's folder of the run's cache, or in a
  folder above the run's folder, could send git's lookup of the ref to another proxy or
  URL.
- A walled run gets the skills and other files of its modules. The home linked to the
  folders of modules outside the checkout, which are not mounted in the container; behind
  a wall, it contains copies of the files that the stack selects, without what `only` or
  `exclude` leaves out.
- A pin's public key that is one valid Ed25519 key and contains `qak_` or `qrk_`, in any
  letter case, after its first character is no longer refused as a secret, in
  `gateway.server.apiary_public_key` of forager.yaml and in `QORY_APIARY_PUBLIC_KEY`. A
  key that starts with `qak_` or `qrk_`, in any letter case, and the pin's `alg` are
  scanned as before.
- A refusal that qory gives while it reads a file, before it runs any program the file
  names, reports a key or entry name, and in forager.yaml an anchor name, that contains
  an access key secret or a run key by its line, without the name: in forager.yaml, an
  unknown key, a key written as an alias, a key written twice, an entry of
  `gateway.credentials`, `gateway.tools`, `gateway.integrations` or `wall.images`, and a
  key or an alias in an integration's `settings`; in qory.yaml, harness.yaml,
  qory-stack.yaml and qory-module.yaml, an unknown key that the YAML decoder reports and
  a key written twice. In those four files, when the decoder reports an unknown key whose
  name has no line break, qory gives only the first such key and leaves out the
  decoder's other refusals; otherwise, each other refusal of the decoder whose text
  contains such a secret gives its line, or the file's path when it has no line, and
  says that qory does not print the decoder's message.
- Where qory has no line to give, it prints "(a name that contains an access key secret)"
  or "(a name that contains a run key)" in place of a name that contains such a secret, in
  these refusals: of an integration, from a program not on the PATH to a credential the
  program defines; of a credential or a tool that Forager refuses for `qory run` or `qory
  gateway`; of a key of `env`, `variants` or a `requires`
  item in qory-module.yaml, an entry `requires` lists, and the variant `variants.default`
  selects; of a variant; of a module's files, of the variant it has for a runtime, and of
  the source, `exclude`, `only` or `link` of its entry in qory-stack.yaml, by the module's
  name at the start; and of a module's `mcp/<name>.json`, by the file's name and by a key
  of the object or of its `env` or `headers`. When the integration's key or the
  credential's or tool's name contains such a secret, each word of the refusal that
  contains one prints a phrase in its place, the program's name and path and a name
  Forager quotes among them. `qory run` and `qory gateway` print the phrase in their line
  about an integration and in their line about a credential that `gateway.credentials`
  shadows. `qory config` prints it in that second line, and in its rows of credentials and
  the variables they read, tools, integrations, images,
  `wall.image`, `wall.env` and `wall.ca_env`. An alias in qory.yaml or harness.yaml whose
  anchor name contains such a secret is refused as "the value is a YAML alias" at its
  line, and a key of an `exclude` or `only` block as "the name at line N". A refusal of
  the YAML decoder that contains such a secret keeps the words qory writes in front of it,
  as for `target.runtime`, unless those words contain one too. A name that contains none
  of `qak_`, `qrk_`, `qecr_`, `qecn_`, `qecp_`, `qecg_`, `qeci_`, `qecd_` and `qecm_`
  prints as before.
- qory prints "(a value that contains an access key secret)" or "(a value that contains
  a run key)" in place of a value that contains `qak_` or `qrk_`, in any letter case: an
  env value, a `harness.launch` command, a `worktree.run.add` or `worktree.run.remove`
  command and what it printed, an MCP server's `env` or `headers` value, a git URL, a
  ref, a model id, an image reference and the other values of qory.yaml, harness.yaml, a
  stack, a module and forager.yaml. It prints the phrase in the rows of `qory config`,
  the tables of `qory harness inspect`, the compose output and the refusals. The name
  phrase replaces such a name in more refusals and rows too: module, entry, export,
  runtime, variable, bind role, link, settings key and devcontainer names among them. A
  path prints the name phrase in place of each part between slashes that contains such a
  secret; a path given alone in a flag such as `--via-ca-file` prints the value phrase.
  A git URL with a password in its user part prints as `https://user:(hidden)@host/…`.
  `qory harness launch` and its `--json` line print the values as written, since a person
  copies that line to run it.
- A Codex run outside the wall loads every skill of the harness. Codex 0.167.2 skips a
  `SKILL.md` that is a link, and the Codex home had the `SKILL.md` of a skill with a
  reference in another of its files as a link.
- A file whose frontmatter has `argument-hint: [file] [--verbose]` or
  `argument-hint: <name>: x` no longer stops the compose. qory reads an `argument-hint` on
  the line of its key as the text after the colon, not as YAML, which refuses such a value.
- `qory worktree remove` stops when `git status` fails in the worktree, and says to check
  the worktree with `git status` or remove it with `--force`, followed by git's error. It
  no longer removes the worktree with `--force` as if it had no changes.
- A run of a work item no longer starts at an older commit when the file of another
  version of the same run cannot be downloaded. The run stops before the fetch with the
  download's error, as it does for the file of the version it starts from.
- A run whose documents have `deliver` takes its start from the versions of the types that
  `deliver` lists. A version of another type that a session stored under the name of a
  delivered artifact is no longer the start, and no longer stops the next run with `no
  start found`.
- `qory run end --reason` refuses six reasons that a starter cannot set: `image_missing`,
  `image_access_denied`, `image_rate_limited`, `image_registry_unreachable`, `released`
  and `cancelled_by_member`. Qory Apiary dropped such a reason from the outcome with no
  message. qory now stops with exit 2 and `Give --reason another code: a starter cannot set
  <reason>.`
- A run from a run code checks the `process.yaml` of each fetched module that its
  repository lists under `exports.modules`, as a command that reads a checkout's
  `qory.yaml` does. Before, the run read the artifact types of a file that nothing had
  checked. A file that does not pass stops the run after the compose, exit 2.
- A run with no run code whose harness has a submit program starts its session with no
  `.qory/outbox` in its copy. A text that a commit of the checkout had there no longer
  opens a draft. When qory cannot remove the outbox of such a run, the line no longer says
  `The run code is used up.`
- A next-session answer whose `inputs.work_item.id` is not the id of the run's work item
  stops the run before the session starts, as the documents of session 1 do. The run closes
  `failed`, exit 1, with `qory run: Report this run to your Qory Apiary admin: its next step
  belongs to a different work item.` Before, the session started with the inputs of the
  other work item on the run's branch.
- A run from a run code that writes and pushes, with a subject that is not a work item,
  went on with no branch: the agent wrote, and qory pushed nothing and stored no output.
  It now stops in the compose step, before the image, the setup and the session, with
  exit 2 and `qory run: Start the workflow <name> from a work item in Qory Apiary.`, then
  `This run is for a <kind>, and the workflow writes only for a work item.` A run at `read`
  or `write-no-push` goes on for a subject of any kind.

### Security

- When qory composes the harness, it no longer starts a program that a git configuration
  among a module's files sets.
- With nested Docker, the agent reaches the daemon only through a filter. It refuses, for
  example, a privileged container, the host's namespaces, added capabilities, devices,
  security options other than `no-new-privileges`, a bind outside the working folder or
  read-write over a read-only path, and a network driver other than `bridge`, with a line
  such as `qory: --privileged is not allowed in this session`. Files a container writes to
  its binds go back to the agent's user when it ends. The daemon no longer reads the image's `/etc/docker/daemon.json`.
- On Copilot CLI, an agent with `writes: []` loses the tools in its list that edit files.
- Only a session of the workflow that a `before_session.pushed_by` names may push or
  withdraw a version of that entry's `artifact`. Any other session, and a run with no
  workflow, gets `Leave <artifact> to a session of <pushed_by>.`, from the run API and from
  the push step alike.
- A setup command in the setup container or a hook at session 1's start stores nothing in
  Qory Apiary: no session runs yet, and Forager answers each request to the run API that
  no running session sent
  with 403 `run_api_no_session`. Before, such a push reached the push checks without
  `--inputs`. A walled run given a run code or a run key now has the run API check also
  when its harness declares no push check, so each connection from behind the wall
  carries one request, a POST to the run API needs HTTP/1.1 with one `Content-Length` and
  no `Transfer-Encoding` or gets 400, a body over the limit gets 413, and a run whose
  check cannot be set stops before its setup.
- Every session of a run reads a hook's program from `target_version`, the commit the
  harness comes from, and no longer from the work item's branch: an agent of an earlier
  stage could push a commit that rewrote a check program, such as one that exits 0, and
  the next stage's hook ran it. A change to a check program now runs once it merges.
- The compose of a run given a run key or a run code no longer reads the checkout's base
  branch, so qory runs no `git worktree list`, `git symbolic-ref` or `git branch` in a
  checkout that the run can write. The run's harness report has no `worktree` section,
  `qory harness inspect` shows no `base branch` line for it, and its `read` row of
  `qory.yaml` no longer lists `worktree.base`.
- When qory cannot remove the Codex home of a run, its line quotes the error, which can name
  a file that the agent wrote in the home: a newline or an escape byte in the name no
  longer reaches the line as it is.
- A later session of a run whose harness document has no stack name takes the stack's
  name from session 1, and no longer reads the checkout's origin remote, which a
  session before could change in `.git/config`.
- A git on this machine that reaches no remote, such as `git init`, `git merge-base` or
  `git commit`, no longer has the password of the run's host proxy or push proxy in its
  environment. Only `git clone`, `git fetch`, `git ls-remote` and `git push` have it.
- The same holds for the stack proxy: when qory fetches a stack's sources, only `git fetch`
  and `git ls-remote` have its password. `git init`, `git remote add`, `git checkout` and
  `git rev-parse` no longer do.
- The push step closes the host proxy before it stores the outputs, so the read credential
  is no longer open while the store waits, up to 60 seconds after a 429.
- The read of the session's `HEAD`, which decides whether the full suite runs and starts the
  snapshot for the session's program hooks, refuses a link that it finds at a folder of
  `.git`, such as `refs/heads`. qory takes such a `HEAD` as one it cannot read: the full
  suite runs, and the session's program hooks do not run and are red.
- An escape sequence inside a secret, or right before it, no longer stops qory from masking
  the secret in the log of a step, in the lines of the machine step or on the status
  descriptor, unless the sequence ends with a byte of the secret: then the rest of the
  secret can show.
- qory keeps the text of a terminal link in a step's log, the status descriptor and the
  machine step lines, and removes the string sequences OSC, DCS, SOS, PM and APC whole from
  them, so a URL that a program prints only inside a terminal link does not show there.
- These errors and lines print "(a value that contains a run key)", or the phrase for
  the kind of key or code, in place of a value that contains `qak_`, `qrk_`, `qecr_` or
  an enrolment code's prefix, in any letter case; line 1 is otherwise as before, and a
  wrong value without one prints as before:
  - `qory run verdict` with a wrong verdict, `qory artifact push` with a wrong type or
    `--name`, and `qory artifact pull <type> --version N` with no version N;
  - `unknown command`, for `qory <arg>` and for a stray argument of a command that
    takes none, and `Unknown help topic` of `qory help <arg>`;
  - a flag's value that is not an int, a bool or a duration, and an unknown flag, as
    `--<value>`, `-<value>` or `---<value>`;
  - the file errors of `qory artifact push <file>`, of `--withdraw` with files, and of
    `qory run verdict escalate --points`;
  - the errors of `qory harness compose -f`, `qory worktree add -f` and `qory run -f`
    that printed the file's path or name, and the compose's `qory` and `retired` rows;
  - an error reading the harness report of `--home`, also for `qory run`;
  - `qory gateway --listen`, also in the cause of a failed lookup of its host;
  - a read-write `--mount` that contains qory's state directory;
  - the `file`, `checkout`, `home` and `base branch` lines of the report that `qory
    harness compose` prints;
  - a run's reason from the server in the line that says how the run ended.
- `qory run end` exits 2 with `Leave the key or code out of --reason.` when `--reason`
  contains a key or a code, before it sends anything. Before, it sent the reason, and the
  server stored it.

- qory builds with Go 1.27.5, and go.mod requires Go 1.27.5. Go's `crypto/x509` returns an
  error for the intermediate certificates that Go no longer trusts (GO-2026-6809,
  CVE-2026-111943), a fix that came in Go 1.27.3. Go 1.27.4 adds security fixes to cgo, the
  go command, the compiler, the linker, and `net/http`, and Go 1.27.5 to `encoding/json`,
  `mime`, `mime/multipart` and `net/http`.
- `qory run pool` starts each run with `--home <the run's folder>/home`, so the run
  composes its harness in the run's folder, outside `work/`, and the pool removes the
  harness with the folder once the run ends. Before, the harness home of a pool's run
  stayed under `qory/homes` in the cache directory after the run.
- Before its first claim, `qory run pool` runs one container from `wall.image` on the
  engine's default bridge network, which tries `169.254.169.254:80` and
  `[fd00:ec2::254]:80` for 2 seconds each. If either connects, or the check cannot run,
  the pool exits 1 and claims no run. Drop both addresses in the host's raw table, on
  PREROUTING and OUTPUT, before Docker starts, and pull `wall.image` before the pool
  starts: the check never pulls it. See Runs of a node pool in `docs/run-pool.md`.
- `qory run pool` gives each run an empty `HOME` in the run's folder, mode `0700`, which
  it removes with the folder, so no run reads the registry logins, Docker settings or git
  configuration under the pool user's `HOME`. It stops with exit 2 when the runs'
  `forager.yaml` sets `wall.mounts`, which every run would see.
- If `pool.runs` is above 1, set `wall.pids_limit` and `wall.memory` in the runs'
  `forager.yaml`; otherwise `qory run pool` exits 2 before its first claim.
- `qory run pool` stops with exit 2 when the runs' `forager.yaml` sets no
  `wall.engine_proxy_file`, so the engine pulls each run's image through the run's
  gateway.
- A walled run's image step holds an exclusive lock of `wall.engine_proxy_file`, waiting
  for it within the limit of the steps before the agent's start, so one run at a time
  pulls through the engine's proxy. Replace the file only while no run is going.
- `qory run` prints `***` in place of a URL's `X-Amz-Signature`, `X-Amz-Security-Token`,
  `Signature`, `sig`, `token` or `access_token` value in its `qory run: fetched` lines,
  in the errors of a fetch and in the last error line. A run given a run key or a run
  code also prints `***` there in place of each query value of a harness source's URL.
  See Secret values in qory's lines in `docs/run-record.md`.
- `qory run` prints `***` in place of each value of `--env` and `wall.env`, the run
  code, the run key, the access key's secret, `QORY_SERVER_SECRET`, the passwords of the
  run's proxies and the values of an in-process gateway's credentials from `env` or
  `file`, each of 8 bytes or more, and of each line of them. It masks its lines, the
  lines of the fetch and of the compose, and their lines in the run's record. A value
  split across two writes is masked whole. `qory run prepare`, `qory run prebuild-step`
  and `qory run pool` mask a URL's signature or token in their output, and `qory run
  pool` also the access key's secret. `qory run resend`, `qory gateway`, `qory run
  register` and `qory run end` mask every line that they print in the same way, with the
  server's variables, the access key's secret and the values that each command reads,
  such as the run key that qory kept for `qory run resend`. See Secret values in qory's
  lines in `docs/run-record.md`.
- `qory run` also prints `***` in place of a whole key of a shape that Forager lists,
  such as one that starts with `ghp_`, `sk-ant-` or `AKIA`. It gives its mask list to
  Forager's session, which masks with it the agent's output, on pipes and on a terminal,
  the output of the setup commands, and the run's record and events, and adds the
  server's variables.
- A walled run given a run key stops with exit 2 when `--env` or `wall.env` passes a forge
  token's variable of Forager's deny list, such as `GH_TOKEN`: `remove GH_TOKEN from
  --env: a walled run given a run key takes a forge token only through the gateway`.

## [0.13.0] - 2026-10-13

### Upgrading

- qory reads only `~/.config/qory/forager.yaml`. Move `runner.yaml` there, and put its
  `egress`, `server`, `credentials` and `integrations` under `gateway:` and its
  `instance` and `run` under `session:`; `wall` stays where it is. A machine that keeps
  only `runner.yaml` runs with none of its settings: no server, no egress policy, no
  credentials, no integrations, no wall and no time limit. The files beside it keep
  applying, so while the `stored-secrets` marker exists a run without a wall is still
  refused.
- `gateway.server.access_key` and `gateway.server.secret` are refused, and so is
  `QORY_SERVER_SECRET` beside a `gateway.server` section: remove them, and connect the
  machine as a node, with `qory access-key enrol <server> <code>` and a code from the
  node's page in Qory Apiary, or with a key generated on that page.
- `qory config` lists the values as `gateway.*`, `session.*` and `wall.*` where it listed
  `runner.*`, and the file's schema is `contracts/harness/v1/forager.schema.json` in
  qory's repository, where it was `runner.schema.json`: point an editor's schema setting
  at it, such as
  `https://raw.githubusercontent.com/qoryai/qory/v0.13.0/contracts/harness/v1/forager.schema.json`.
- Forager keeps its registry of walled runs under `$XDG_STATE_HOME/qory-forager/walled`,
  else `~/.local/state/qory-forager/walled`, where it was `qory-runner`. A walled run an
  earlier qory started is not among the earlier walled runs this one checks a new run
  against, so let such runs end before upgrading.
- For a node's or node pool's access key, a server's configuration lists in `workspaces`
  exactly one id, the workspace the node or pool belongs to, `ws_` and 16 lower-case
  Crockford base32 characters, such as `ws_f1xt0re000000000`, and one without it is
  refused: the run does not start. For a gateway's access key it lists no `workspaces`,
  since the gateway takes each run's workspace from the run's run key, and one that lists
  any is refused: `qory gateway` does not listen. A server you run yourself must do the
  same.
- A self-hosted server's discovery must now name `run`; Forager refuses one without it.
- A self-hosted server's discovery must now name `node_id` and `apiary_public_key` too;
  Forager refuses one without them.
- A self-hosted server must now check each request's Ed25519 signature by the machine's
  access key and sign each answer, as the Forager contract defines at 0.7.0; a machine
  refuses an answer that is not signed by a key it pins.
- A server or receiver you run yourself reads `forager_version` where the events carried
  `runner_version`, the reason `gateway_lost` where it was `runner_lost`, a `dataschema`
  under `https://qory.dev/contracts/forager/v1/` where it was under
  `https://qory.dev/contracts/runner/v1/`, and the User-Agent `qory-forager/<version>`
  where it was `qory-runner/<version>`. `dev.qory.ping` is gone, and nothing is posted in
  its place; a run registers at the run endpoint.
- A machine that holds an access key runs walled only: every run there needs a wall, or
  it is refused before it starts, `key_needs_wall`, whether the key comes from
  `access-key-secret` or a key file beside it, from `QORY_ACCESS_KEY_SECRET`, and, against
  the server, from `--access-key-secret-fd` too. `--local` and a `forager.yaml` without a
  server are included, except for a key given by `--access-key-secret-fd` alone. Give the
  machine a wall, or keep the key with a starter, such as a CI, and run the machine behind
  a gateway with the run key `qory run register` gets.
- A run's policy file in mode `observe` keeps its `egress.paths` under a `forager.yaml`
  `gateway.egress` in mode `enforce`: the proxy reads the requests to those hosts and
  holds them to the paths, so such a run needs a wall. Before, the file's path rules were
  dropped.
- `forager.yaml` refuses an entry that is not a string in any of its lists of strings:
  `gateway.egress.allow` and `deny`, a credential's `adapter`, `hosts`, `paths` and
  `placeholders`, a tool's `command`, `serves` and `placeholders`, and `wall.env`,
  `wall.mounts` and `wall.ca_env`. A null, a number, a boolean, a list or a mapping is
  refused by its index, without its value; quote an entry such as `"123"` or `"true"` to
  write it as a string.
- `gateway.egress.allow`, `deny` and the hosts of `gateway.egress.paths`, like those of
  a policy from `--policy` or the server, take a host name of ASCII letters, digits,
  hyphens and dots, or an IPv4 address in canonical form, such as `192.0.2.1`. A host
  whose last label is all digits, or `0x` and hex digits, is read as an address, so
  `api.example.123` and `127.1` are refused: a `gateway.egress.allow` or `deny` entry or
  a `gateway.egress.paths` key when `forager.yaml` is read, and a policy's entry when
  the run starts, with "egress.<list> holds <entry>, which is neither a host name nor an
  IPv4 address in canonical form". The gateway refuses an agent's request to a host that
  is neither such a name nor an IP address in canonical form with the rule
  `wall:host-form` and a `403`.
- `qory run` records each run in qory's state directory, and `qory run resend` reads no
  record under `.qory/runs` in the checkout, so it sends none of the runs recorded there:
  remove `.qory/runs`.
- `qory run resend` sends nothing of a run that had no server, such as a `--local` run's:
  its record stays where it is.
- With a server, a checkout keeps the `forge` and `repository` of its first run the
  server accepts: after changing the origin remote, run once with `--relabel`, or the run
  is refused, `labels_changed`.
- The gateway adds no search domain to a host the agent requests: write each host's full
  name, in the request and in the run's egress lists.
- A mount that is, contains or lies inside qory's configuration directory or its state
  directory, such as your home directory, is refused, `mount_contains_forager_files`, and
  so is a mount or the workspace whose path goes through a link inside the workspace or
  a writable mount and resolves outside that place, `mount_through_link`: mount a
  narrower path, or list the link's target itself.
- A walled run takes `harness.home` from the `qory.yaml` in qory's configuration
  directory alone. Without `--home`, it is refused when a checkout's `qory.yaml`, or one
  in a directory above it, sets a `harness.home` that puts the home anywhere but where
  the configuration directory's file, or the default if that file sets none, puts it:
  move such a `harness.home` into the configuration directory's file.
- The harness's variables are no longer written into Claude Code's `settings.json` or
  Codex's `config.toml`: start the runtime with `qory harness launch` or `qory run`, run
  `qory harness compose` again in each checkout, and use Codex 0.76.0 or later, or set
  `ignore_default_excludes = true` in a settings fragment, to keep the names that contain
  `KEY`, `SECRET` or `TOKEN`.
- `qory harness compose` takes a branch's current commit on every compose, where it kept
  the cached one until `--update`: set a git source's `ref` to a tag or a full commit id
  to keep it where it is.
- `forager.yaml` is one YAML document: remove a second one, an empty one after a
  trailing `---` included, or the file is refused.
- `wall.env` and `--env` refuse `QORY_ACCESS_KEY_ID`, `QORY_ACCESS_KEY_SECRET`,
  `QORY_APIARY_PUBLIC_KEY` and `QORY_RUN_KEY`. A walled run that passes a `QORY_`
  variable other than `QORY_RUN_ID` and `QORY_RUN_SOCKET`, by `wall.env`, `--env` or the
  harness's `env`, is refused before it starts, `variable_reserved`: remove it. A run
  leaves out a value of `wall.env`, `--env` or the harness's `env` whose name is on the
  deny list of the Forager contract, `denied-variables.json`, such as `PATH`,
  `DOCKER_HOST` or `HTTPS_PROXY`, and one of a variable the launch template sets, such as
  Codex's `CODEX_HOME`; `qory run` says so for `--env`.
- `qory run` exits 1 when it gets a signal while the runtime runs, whatever the runtime's
  status, and when the gateway records the run as failed or lost after the runtime
  exited 0: a script that reads the exit status sees 1.
- Needs `github.com/qoryai/forager` 0.7.0, contract `v1` revision 1 as amended in 0.7.0.

### Added

- Messages and docs name Qory Apiary where they mean the Qory Apiary server: the node's
  page, its owners and administrators, and where a key is revoked.
- Every request to the server is signed with the machine's Ed25519 access key, and every
  answer is verified under the server's keys the machine pins. `forager.yaml`'s `gateway.server`
  section is `url`, `access_key_id` and `apiary_public_key`; `QORY_ACCESS_KEY_ID` and
  `QORY_APIARY_PUBLIC_KEY` hold the id and the pin when the file does not, and a value set
  in both is refused. The secret is read from `QORY_ACCESS_KEY_SECRET`, else from the
  file `access-key-secret` beside `forager.yaml`, which is read only when it is a regular
  file you own that grants nothing to the group or others, in a directory that is yours
  alone. The Forager contract's published fixture key is refused, as a secret or in the
  pin. Every qory command reads the three variables into memory when it starts and
  removes them from its environment before it starts anything, so no session, worktree
  command, tool or integration inherits them; `wall.env` or `--env` naming one is
  refused.
- Each machine is an instance of its node, named on every request: its id is kept in
  `instance-id` beside `forager.yaml`, replaced when it was not made on this machine, and
  `session.instance.name` sets its display name, the host name unless set. `qory run` prints the
  node and the instance, and `qory config` lists `gateway.server.access_key_id`,
  `gateway.server.apiary_public_key` by fingerprint and `session.instance.name`.
- `qory run` and `qory run resend` say what a refusal of the server means and what to do:
  `unauthorized`, `answer_unsigned`, `instance_limit` and `apiary_public_key_missing`.
- When the server lists stored secrets for the machine's access key, qory writes the
  marker `stored-secrets` beside `forager.yaml`. While it exists, an unwalled run that
  contacts no server, `--local` included, is refused, `server_needs_wall`, until a
  server's configuration read with the secret of `access-key-secret` lists none.
- A walled run that cannot ask Docker whether an earlier walled run on this machine is
  still going is refused before anything is bound, `engine_unreachable`: `Docker could
  not be asked whether an earlier walled run is still going, so the run does not start`,
  and adds `If docker ps --all --filter label=dev.qory.run=<id> lists no container, or
  that Docker is gone for good, delete <entry>`, with the earlier run's id and the path
  of its registry entry.
- `wall.images` in `forager.yaml` defines the agent's images by name, each with `ref`, its
  reference, and when it needs them `runtime`, the container runtime the wall starts it
  under, and `docker`. A run's policy selects one by its name, `image: <name>`, from the
  server or from `--policy`, and its selection wins over the default. `wall.image` sets
  the default and `--image` another for one run, each a name of `wall.images` or a
  reference, a name read as that image first. A `--policy` that selects an image
  `wall.images` does not define, or selects one for a run without a wall, is an input
  error before the run starts. A run whose `--policy` selects an image needs no
  default; a machine that reports to a server sets `wall.image`, because the server's run
  configuration arrives once the run starts and may select none, and the refusal says
  so. A name defined twice, a key an image does not have, and `docker: true` without a
  `runtime` stop every command, the way any mistake in `forager.yaml` does. `qory config`
  lists each image with its runtime and its daemon, and shows whether `wall.image` is a
  name of `wall.images` or a reference. `dev.qory.run.started` names the image a run
  started in, with `image_name`, and `container_runtime` and `docker: true` when they
  apply; `dev.qory.run.policy_applied` records the policy's `image`.
- `gateway.tools` in `forager.yaml` defines the machine's tools: a program, by its
  absolute path, that Forager starts for a run outside the container and that receives
  the requests to the hosts it `serves`. A run's policy selects tools by name, with an
  argument, as it selects credentials, and a tool needs a wall. `qory config` lists each
  tool.
- `qory run` keeps the labels a checkout's origin remote gives, `forge` and `repository`,
  from the checkout's first run the server accepts, in `labels/` beside `forager.yaml`. A
  later run whose origin gives others does not start, `labels_changed`, exit 2, until it
  is run with `--relabel`: the server chooses a run's policy by its labels, and an agent
  can rewrite `.git/config`. Labels given with `--label` are used as given.
- forager.yaml `gateway.egress.paths`: the paths a run may request on a host, for every
  run on the machine, with or without a server. With it set, every run needs a wall.
- Nested Docker, a Docker daemon inside the wall, separate from the machine's, experimental: an image with `docker: true` under
  `runtime: sysbox-runc` starts with `qory run nest`, a hidden verb of `qory`'s Linux
  build, as the container's entry point. It runs Forager's `wall.Nest`: `dockerd` on
  its Unix socket alone, then the agent as its user with no capabilities. The containers
  the agent starts are inside the wall, and what they reach goes through the proxy and
  is recorded. Define such an image only where every run may get one: any policy can
  select it. The helper makes `/run/qory` root's with mode `0755` and the agent's docker
  configuration beneath it the agent's alone, so the agent's `docker` command reads it
  and the containers it starts get the proxy. `dockerd`, `containerd`, `runc` and
  `iptables` come from the image's system directories, and the daemon gets none of the
  run's environment but the proxy and the run's certificate bundle. It needs Docker Engine
  28 or later; Forager refuses the run on an older engine.
- The images the wall runs the agent in, defined under `images/` and built by hand for
  linux/amd64 or linux/arm64; they are not published. `agent` holds Claude Code 2.1.273,
  the version Forager's descriptor is written against, git, gh 2.101.0 and Node 24 on
  Debian 13, with `HOME=/home/agent` writable by any user, no setuid or setgid file and no
  entry point. `agent-docker` adds the daemon and command of Docker 29.8.1, for nested Docker,
  which `qory run nest` starts when `wall.images` defines the image with
  `docker: true`. `agent-go` and `agent-go-docker` add Go 1.27.1 to each. Every version and
  sum is a build argument, every download is checked against its sum, and Debian's
  packages come from the snapshot the base image was built from. A workflow builds the
  four on a change to them and checks them, and pushes them nowhere.
- `qory image check [image...]` checks an image against what the wall needs of it, and
  `wall.image` when no image is named; a name of `wall.images` is read as that image's
  `ref`, as `qory run` reads `--image`. From outside it reads the image the engine holds:
  its platform, `HOME` in its environment, whether the reference is pinned by digest, and
  every file, as `docker export` writes them, for one that is setuid or setgid or has
  file capabilities. Then it starts the image as the wall starts the agent, as a user
  the image does not know, with no capability and no network, and qory's Linux build,
  `wall.helper` or on Linux qory itself, checks from inside: `HOME` takes a file, the
  authorities are where the wall reads them, `/bin/sh` is there for the runtime's hooks
  and the session's API-key approval, `claude` is the descriptor's version, and `git` and
  `gh` run. It reports whether `dockerd` is in a system directory, with what it runs. The
  exit status is 1 when a check fails.
- `qory access-key enrol <server> <code>` enrols a new access key with a code an owner or
  administrator in Qory Apiary created. It checks the code against the pin the machine has
  before it makes a key, takes the key lock, refuses while a run without a wall is live,
  refuses, naming `--replace`, when `access-key-secret` exists unless it holds the key
  made for the same code, retried within its 15 minutes, writes the `stored-secrets`
  marker, keeps the new secret in `access-key-secret.new`, mode `0600`, prints its
  fingerprint and posts the enrolment. The server's signed answer moves the secret to
  `access-key-secret` and writes `gateway.server.access_key_id`, and `gateway.server.url` and
  `gateway.server.apiary_public_key` where the section has none, into `forager.yaml`, keeping its comments, its order and every other
  key; the pin is the server's keys the code carries. The same command within the code's
  15 minutes retries with the same key. Enrol keeps the server's verified 201, with the
  request it answers, in `enrolment-answer`, mode `0600`, until the enrolment is
  finished, and after a stop the same command finishes the enrolment from it, at any
  time, without asking the server again. A used or expired code and a refused key move the
  secret made for the code aside from `access-key-secret.new` and say a new code is
  needed; a refused enrolment never moves or changes `access-key-secret`; a node that already holds
  two keys keeps it, and the same command succeeds once an owner or administrator in
  Qory Apiary has revoked one; an answer that does not verify changes nothing.
  With `--print` enrol writes no key or setting and prints `QORY_ACCESS_KEY_ID`,
  `QORY_ACCESS_KEY_SECRET` and `QORY_APIARY_PUBLIC_KEY` for a starter's settings, such as
  a CI's, and says that only `QORY_ACCESS_KEY_SECRET` belongs in the starter's secret
  store. The key is for another machine, so enrol `--print` reads only
  `session.instance.name` from `forager.yaml`:
  its `gateway.server` section neither applies nor stops the command, even where it and the
  variables set the same value, and the code is checked against `QORY_APIARY_PUBLIC_KEY`
  when it is set. Without `--print` enrol refuses when qory started with
  `QORY_ACCESS_KEY_ID`, `QORY_ACCESS_KEY_SECRET` or `QORY_APIARY_PUBLIC_KEY` set. Enrol
  refuses a server over http to another host than `localhost`, `127.0.0.1` or `[::1]`
  before it makes a key. It refuses a key or a pin of the Forager contract's published
  fixtures.
- `qory access-key enrol --replace <server> <code>` moves a machine that holds a key to a
  new one, and the old key stays in use until the new one is active. The new key's
  secret waits in `access-key-secret.new`, mode `0600`, and `access-key-secret` and
  `forager.yaml` stay as they are until the server's signed answer, so an enrolment that
  fails leaves the old key working. Then the new secret takes the old one's place,
  `forager.yaml` names the new key, and the old secret is removed; enrol ends with
  `revoke the old key <id> on the node's page, unless it is revoked already: until then
  it still works on Qory Apiary`. Before the server's answer, the same command within the
  code's 15 minutes retries with the new key; after it, the same command finishes the
  replacement from the kept answer, at any time. The
  enrolment never uses the old key, so a revoked one is replaced too. On a machine
  without a key, `--replace` enrols as the command does without it; with `--print` it is
  refused.
- `--access-key-secret-fd <n>` on `qory run` and `qory run resend` reads the access key's
  secret from that file descriptor, 3 or above, and closes it; it wins over
  `QORY_ACCESS_KEY_SECRET` and the `access-key-secret` file.
- `qory run --kind`, `--title`, `--subject` and `--details` say what a run is about: its
  kind, its title, what it works on, `type=<type>,ref=<ref>` with `url=` and `title=` when
  known, such as `type=ticket,ref=7`, and a JSON object of the caller's, from a file
  or from stdin. They go into `about` on `dev.qory.run.started` and no other event, and
  into the run's registration, where they never choose the run's policy. A subject's
  `title=` takes the rest of the value, commas included, so a title passes as it is. A
  value the Forager contract does not take is an input error, and the run does not
  start.
- `qory gateway` runs this machine's gateway as a service for the runs of other
  machines, on `gateway.listen` of `forager.yaml`, or on `--listen`, which wins, until
  SIGINT or SIGTERM; then it takes no new run, sends what it holds, prints
  `qory gateway: stopping` and `the gateway stopped`, and exits 0. It is the node toward
  Qory Apiary with this machine's access key, read as `qory run` reads it,
  `--access-key-secret-fd` included, and prints each integration it describes,
  `qory gateway: node <node-id>, instance <instance-id>` and
  `qory gateway: listening on <addr>`. Before it listens it refuses a `forager.yaml`
  without a `gateway` section, an address that is missing or not host:port, and no
  `gateway.server`. It always serves TLS, whatever the address: without `gateway.tls` it
  refuses, `gateway.tls is required with gateway.listen: a gateway serves other machines`.
  It needs a gateway's access key: once Qory Apiary's configuration names another node,
  it refuses, `qory gateway needs a gateway's access key, and this one is node <id>'s:
  enrol a key with a code from the gateway's page in Qory Apiary`. Enrolling a gateway's
  key says `enrolled as … in the gateway ng_…` and `the key is active: the gateway can
  serve runs`. A machine whose runs go through it names no gateway: each run brings a run
  key that names this gateway. For a starter or a machine with a separate access key that reaches
  Qory Apiary only through it, it
  passes on enrolment, the server's configuration, registrations and outcomes,
  unchanged, and nothing else. Forager keeps the gateway's directory in qory's state
  directory, `gateway/`: its certificate authority, `authority/ca.pem`, and its
  runs' records. See `docs/gateway.md`.
- `forager.yaml` takes `gateway.listen`, host:port, and `gateway.tls.certificate` and
  `gateway.tls.key`, both or neither. A path in them is relative to the directory of
  `forager.yaml` unless it is absolute. `qory run` does not use them. `qory config` lists
  them, the paths as written and never what a key or secret file holds, and
  `forager.schema.json` defines them.
- `qory run resend` to the server sends nothing of a run the server never opened, whose
  registration it never accepted, or of a run that had no server, such as a `--local`
  run's, and leaves its record as it is: it says `the server never opened run <id>, so
  there is nothing to send; its record stays in <dir>`, exit 0. Until now the record of
  a run with no server was closed and sent.
- `qory run resend` of a run the server stopped during the run sends nothing and exits 1.
  One the server stops during the resend says how many events it accepted and how many
  were not sent, and that those stay in the run directory; it no longer points at
  `undelivered`, which holds none of them.
- `qory run register` registers a run as its starter, for a job a runner behind a
  gateway runs: it signs the registration with the node pool's access key, read as
  `qory run` reads it, `--access-key-secret-fd` included, and writes the run key the
  server answers with to the descriptor `--run-key-fd` names, 3 or above. stdout gets
  nothing, every other line goes to stderr, and nothing is written on the machine. It
  takes `--run-id`, `--instance-id`, the runner the run takes a place on, by default the
  run's id, and `--attach-within`, how long the runner has to start the run, and
  `qory run`'s `--label`, `--kind`, `--title`, `--subject` and `--details`; it adds no
  `forge` or `repository` by itself. It prints `qory run register: node <id>, instance
  <id>` and `qory run register: run <id>, through the gateway <host>, to start by <time>`.
  It refuses a `forager.yaml` without a server, no `--run-key-fd`, one below 3 or one
  that is not open, and a gateway's access key, and says what the server's refusals
  mean: `no_default_gateway`, `gateway_not_serving`, `gateway_without_key`,
  `node_is_direct`, `gateway_key`, `instance_limit`, `run_id_used` and
  `answer_unsigned`. A run key it cannot write once the run registered is said with `end
  the run with qory run end <run-id>`. See `docs/run.md`.
- `qory run end <run-id>` gives the server a run's outcome as its starter: `--outcome
  completed`, `failed` or `cancelled`, with `--reason`, a code of the starter's;
  without `--outcome`, the run is cancelled, with no outcome given. A run still running
  ends, and its runtime is stopped. It signs with the node pool's access key, read as
  `qory run register` reads it, and prints `✓ the server records the run <id> as
  <outcome>[: <reason>]`. A run has one outcome: the same one again gets the same
  answer, and another is refused, `outcome_given`. It refuses `--reason` without
  `--outcome`, a reason that is not a code or is one of Forager's, and a gateway's
  access key.
- `qory run` goes through a separate gateway when it is given a run key, by
  `--run-key-fd`, 0 for stdin or a descriptor of 3 or above, or by `QORY_RUN_KEY`: it
  starts no gateway itself, reaches the gateway the run key names, and prints `qory
  run: through the gateway <host>, run <run-id>`. qory takes `QORY_RUN_KEY` out of its
  environment when a command starts, as it does the access key's variables, so no
  program it starts receives it; `wall.env` or `--env` naming it is refused. A run key
  given both ways is refused, and so is a value that is not a run key, `QORY_RUN_KEY is
  not a run key: <reason>` or `--run-key-fd <n> gives no run key: <reason>`, naming the
  part that is wrong and never the value. Before anything starts it refuses `--local`,
  `--policy`, an access key on the machine, in a file beside `forager.yaml`, a variable or
  `--access-key-secret-fd`, a `gateway` section, and `--label`, `--kind`, `--title`,
  `--subject` and `--details`, which go to `qory run register`; it sends no `forge` or
  `repository` of the checkout's. `qory run resend` takes the run key the same two ways,
  `QORY_RUN_KEY` needing no wall there, and sends a record that went through a separate
  gateway to that gateway; with a run key given, a record made by a gateway the run started
  itself is refused, since it goes to the server. `docs/run.md` says that an unwalled agent
  behind a gateway holds at most the run key, and that within the live run, whoever holds
  it can post events and open proxy connections as the session, for that run only.
- An unwalled run with `QORY_RUN_KEY` set is refused before anything starts,
  `run_key_needs_wall`, since an unwalled agent can read the environment qory started
  with. A walled run still takes it, and an unwalled one takes the run key from
  `--run-key-fd`.
- `gateway.server.via` in `forager.yaml` is the gateway a machine reaches the server
  through: `url`, an https URL of a host and an optional port, with nothing after, and
  optional `ca_file` and `certificate_sha256`. `qory access-key enrol --via <url>`, with
  `--via-ca-file` and `--via-certificate-sha256`, enrols through that gateway and writes
  `gateway.server.via`; enrol without `--via` goes through the one the file names.
  `qory run register` and `qory run end` go through it too. `qory config` lists
  `gateway.server.via.url`, `(none: the server is reached directly)` without one, and its
  `ca_file` and `certificate_sha256` with one, and `forager.schema.json` defines it.
- A machine with a separate access key and `gateway.server.via` registers each run itself,
  through that gateway, with its labels and what it is about, and runs it through the
  gateway the run key names. It keeps the run key in `run-keys/<run-id>` beside
  `forager.yaml`, mode 0600, until nothing of the run is left to send or the gateway has
  ended the run, and `qory run resend` reads it from there. The server's refusals of the
  registration say `this machine's node`, and `node_uses_gateway`, on a machine without
  `gateway.server.via`, says to set it. A resend to the server, of a run that started its
  gateway itself, is refused while `gateway.server.via` is set.
- On a machine with a separate access key and `gateway.server.via`, `qory run` refuses each
  key of the `gateway` section beside `gateway.server`, such as `gateway.egress`,
  `gateway.credentials` and `gateway.integrations`, before anything starts or registers,
  exit 2, one line per key: `<file>: gateway.<key> does nothing on this machine:
  gateway.server.via sends its runs through a gateway, which holds their policy,
  credentials, tools and integrations; remove gateway.<key>, or remove gateway.server.via`.
  `qory run --local` starts a gateway itself, which reads their policy, credentials
  and integrations, and is not refused.
- `qory gateway` refuses `gateway.server.via` before it starts, exit 2: `<file>:
  gateway.server.via does nothing for qory gateway: a gateway reaches the server directly;
  remove gateway.server.via`.
- On a machine that holds an access key, every run needs a wall: an unwalled run is
  refused before it starts, `key_needs_wall`, naming where the key is, `access-key-secret`
  or a key file beside it, `QORY_ACCESS_KEY_SECRET` or `--access-key-secret-fd`. `--local`
  and a `forager.yaml` without a server are included: `QORY_ACCESS_KEY_SECRET` refuses an
  unwalled `--local` run too, while a key given by `--access-key-secret-fd` alone, which
  qory reads and closes before anything starts, refuses no run that contacts no server.
  `qory run` under a gateway's access key is refused before the run registers: `this
  machine's gateway serves other machines and runs no sessions; give this machine a separate
  node`.

### Changed

- The integration description schema is the one in `github.com/qoryai/integrations`
  0.3.0, `contracts/integration/v1`.
- A run's policy file in mode `observe` keeps its `egress.paths` under a `forager.yaml`
  `gateway.egress` in mode `enforce`: the proxy reads the requests to those hosts and
  holds them to the paths, so such a run needs a wall. Before, the file's path rules were
  dropped.
- Of a policy's path rules, the entry for the most specific host pattern that matches
  holds a host: its name before a `*.` entry, a longer suffix before a shorter.
- A run behind a separate gateway whose gateway Qory Apiary no longer lets serve the
  run's workspace, decided as at the attach, gets a signed `410` `workspace_not_served`
  to its next batch or reload: the gateway sends no more of the run's events, and the
  run goes on, its record keeping every event. A run request for a workspace the gateway
  may not serve is refused by Qory Apiary at the attach, `409` `workspace_not_served`,
  and the gateway no longer checks the run key's workspace against its discovery; the
  gateway's attach of the run again after the `410` is refused the same way.
- `gateway.egress.allow`, `deny` and the hosts of `gateway.egress.paths`, like those of
  a policy from `--policy` or the server, take a host name of ASCII letters, digits,
  hyphens and dots, or an IPv4 address in canonical form, such as `192.0.2.1`. A host
  whose last label is all digits, or `0x` and hex digits, is read as an address, so
  `api.example.123` and `127.1` are refused: a `gateway.egress.allow` or `deny` entry or
  a `gateway.egress.paths` key when `forager.yaml` is read, and a policy's entry when
  the run starts, with "egress.<list> holds <entry>, which is neither a host name nor an
  IPv4 address in canonical form". The gateway refuses an agent's request to a host that
  is neither such a name nor an IP address in canonical form with the rule
  `wall:host-form` and a `403`.
- The gateway reaches a host an agent requests exactly as it is written, with no search
  domain added: a name of one label is reached as written, at the addresses the hosts
  file gives it or else from a name server, so a host that only a search domain
  completed needs its full name, in the request and in the run's egress lists.
- `forager.yaml` refuses an entry that is not a string in any of its lists of strings:
  `gateway.egress.allow` and `deny`, a credential's `adapter`, `hosts`, `paths` and
  `placeholders`, a tool's `command`, `serves` and `placeholders`, and `wall.env`,
  `wall.mounts` and `wall.ca_env`. A null, a number, a boolean, a list or a mapping is
  refused by its index, without its value; quote an entry such as `"123"` or `"true"` to
  write it as a string.
- The runner library is now Forager, `github.com/qoryai/forager`, and qory says
  Forager, the gateway, the session or the wall where it said the runner. The machine's
  file is `~/.config/qory/forager.yaml`, in place of `runner.yaml`, which qory no longer
  reads. Its sections follow Forager's parts: `gateway` holds `egress`, `server`,
  `credentials` and `integrations`, `session` holds `instance` and `run`, and `wall`
  stays where it was. What each section holds is unchanged, and the files beside it keep
  their names. `qory access-key enrol` writes under `gateway.server`. `qory config` lists
  the values as `gateway.egress.*`, `gateway.server.*`, `gateway.credentials.*`,
  `gateway.integrations.*`, `session.instance.name`, `session.run.*` and `wall.*`, the
  flags of `qory run` name their key by its section, such as `forager.yaml:
  session.run.timeout`, and the schema is `forager.schema.json`. A mount that holds
  Forager's files is refused with `mount_contains_forager_files`; a record `qory run
  resend` closes without an exit gets the reason `gateway_lost`; `dev.qory.run.registered`
  and `dev.qory.run.started` carry `forager_version`; and every request to the server
  carries the User-Agent `qory-forager/<version>`.
- `qory run` records each run outside the checkout, in qory's state directory:
  `~/.local/state/qory/runs/<checkout>-<hash>/<id>/`, under `$XDG_STATE_HOME/qory` when
  that is set to an absolute path, with `<hash>` the first 12 hex digits of the SHA-256
  of the checkout's full path, links resolved. The state directory, its `runs`
  directory and the checkout's folder are mode 0700. When the run ends, qory names its
  record, `qory run: the record is in <folder>`, once: the lines that end a run, such as
  `claude exited 0`, name no path. `qory run resend <id>` finds the record from the
  checkout. Behind a wall, a mount of, inside or holding the state directory, or one that
  is or holds a link on the way to it, is refused, `mount_contains_forager_files`. For
  the directory, qory says `the mount <path> contains <dir>, which holds qory's run
  records; the agent could change them, so the run does not start. Mount a narrower
  path`, and `the agent could read them` for a read-only mount. For a link, it names the
  link: `the mount <path> contains <link>, which leads to qory's run records; the agent
  could point it elsewhere, so the run does not start. Mount a narrower path`, without
  `; the agent could point it elsewhere` for a read-only mount. A refusal of the checkout
  or the working directory names it `the workspace <path>`.
- The harness's environment is the launch's, and no file a runtime reads holds it.
  Claude Code's `settings.json` has no `env`, and Codex's `config.toml` no
  `shell_environment_policy.set`. `qory harness launch` sets every variable through
  `env`, and `--json` lists them all under `env`:
  - `QORY_HARNESS_HOME`, the home, first.
  - Then the fixed variables, which qory sets: the launch template's, and nothing else.
  - Then the defaults, what an author wrote: `env` in `qory.yaml`, the `env` of
    `harness.launch.<runtime>`, the `env` a settings fragment sets, Claude Code's
    `settings.json` `env` or Codex's `shell_environment_policy.set`, and what the modules
    export.

  The variables layer: a fragment's, the modules' exports over them, `qory.yaml` over
  both. Every runtime with a launch template gets them, Gemini CLI, OpenCode, Cursor,
  Copilot and Amp too; `goose` and `any` have no launch and get none. Codex passes its
  environment to every command it runs. Codex 0.76.0 or later filters no name by default;
  an older Codex drops the names that contain `KEY`, `SECRET` or `TOKEN`, unless a
  settings fragment sets `ignore_default_excludes = true`. The report records them per
  runtime under `launch_env`, each with its value and where it comes from, and `fixed`
  false, since every one is a default; `qory harness inspect` lists them as defaults with
  their source. `qory harness compose --check` compares them with the report's, so a
  changed export, `qory.yaml` `env` or fragment variable is stale, one row
  `launch_env/<runtime>/<NAME>` each. `qory run` passes them to Forager as defaults,
  the template's variables as fixed, and the home, which Forager sets as
  `QORY_HARNESS_HOME`. A module's export is a default like the others: the server's
  value, `--env` and `wall.env` win over it, and the deny list leaves out one whose name
  it holds. They reach the agent in the container and outside it alike.
- `qory run` starts Forager's gateway on this machine for each run: it holds the proxy,
  the policy, the credentials and the access key, and sends the run's events to the
  server; the session speaks to it alone, and records its events in the run's
  folder as `session.jsonl`.
  `forager.yaml`'s `gateway.egress` narrows the `security_policy` of a server's run
  configuration. A server's run configuration may carry variables: they reach a walled
  run's agent, and an unwalled run gets none of them. Forager's `wall.Nest` makes
  `/run/qory` root's with mode `0755`, so the agent's `docker` command reads its
  configuration beneath it. An interactive Claude Code run with an API key behind the
  wall starts through the session's approval script, `/bin/sh` and `approve-key.sh` in the
  run directory, which pre-approves the key's placeholder; `dev.qory.run.started`
  records that command. `dev.qory.run.started` carries `about`, and `opened_by`, which is
  `session` on every run qory starts. `dev.qory.run.exited` gives the run's outcome as its
  `state`, `succeeded`, `failed` or `cancelled`: `cancelled` with the reason `timeout` at
  the time limit, `run_closed` as its reason when the gateway stopped during the run, and
  `gateway_lost` when `qory run resend` closes the record of a run whose Forager process
  died. When the run's gateway ends the run itself, its record gives `session_lost`, and
  the session's record, `session.jsonl`, gives `batch_refused` when the gateway
  refused a batch of its events and `session_lost` when the session sent it nothing for
  1m30s; `qory run` then says `the run failed: its events could not be recorded, and
  <runtime> was stopped` or `the run was lost: it lost contact with the gateway for
  1m30s, and <runtime> was stopped`, and exits 1.
- A run registers with the server before it starts: Forager's gateway posts it, signed,
  to the run endpoint the server's discovery names, with the run's labels and `about`,
  and the answer is the run configuration; `about` never chooses the run's policy. For a
  node's or node pool's access key, the discovery lists the workspace the node or pool
  belongs to in `workspaces`, and one without it is refused. A refusal names the
  request, such as `register <url>: instance_limit (status 409)`. The record's first
  line is `dev.qory.run.registered`, in place of `dev.qory.ping`, and is not sent to the
  server. It names the run's `workspace`, the one discovery lists, its `node_id`,
  discovery's, and its `instance_id`, the instance id the registration was signed with.
  `qory run resend` of a record that holds no event sends nothing and says the server
  never opened the run, exit 0, where it failed.
- `qory run` says how a run ended as its outcome, then its reason, and never who ended
  it: `✓ the run completed: <reason>`, `✗ the run failed: <reason>`, `✗ the run was
  cancelled: <reason>` or `✗ the run was lost: <reason>`, with `, and <runtime> was
  stopped` when the run ended while its runtime ran. A reason of Forager's is said in
  qory's words, and the run's starter's as it gave it, with spaces for underscores, such
  as `✓ the run completed: all checks passed, and claude was stopped`. The time limit
  says `✗ the run was cancelled: it reached the time limit of <d>, and <runtime> was
  stopped`, exit 124 as before, and the session's line about it is no longer printed. A
  signal `qory run` gets while the runtime runs says `✗ the run was cancelled: qory run
  got SIGTERM, and <runtime> was stopped`, exit 1, whatever the runtime's status; one that
  comes after the runtime exited changes neither its line nor the exit status. A signal from
  elsewhere that kills the runtime says `✗ <runtime> ended on the signal SIGKILL`, in place of
  `✗ <runtime> was ended by <signal>`. A run the gateway stopped during the run says so,
  where it said nothing: `✗ the run failed: the gateway stopped during the run, and
  <runtime> was stopped`. When the gateway the run starts itself records the run's end after the
  runtime exited by itself, a second line follows the runtime's, such as `✗ the run was lost: it lost
  contact with the gateway for 1m30s` or `✗ the run failed: its events could not be
  recorded`, and the exit status follows it, 0 when the run completed and 1 otherwise; an
  end that agrees with the runtime's exit adds no line. The gateway's line that it
  ends the run, and its line of events the server did not accept, are no longer printed
  beside qory's.
- Behind a separate gateway, a run its starter ends with `qory run end` says the
  starter's outcome and reason, `✗ the run was cancelled, with no outcome given, and
  <runtime> was stopped` when it gives none, and exits 0 when the run completed, 1
  otherwise. A run that ended before its runtime started says `✗ the run did not start:
  it has ended already`.
- `qory run resend` through a separate gateway says a run that had ended in one line,
  `✗ the run has ended (<outcome>[: <reason>]), so no more of its events are taken; they
  stay in <dir>`. `qory run resend` to the
  server says `✓ the record had no end, and now ends as lost: its end was never recorded`
  where it said `the record had no exit and was closed with the reason gateway_lost`, and
  `✗ the server wants no more events of the run <id>; …` without the status. Forager's
  lines of events the server did not accept, and that the server wants no more events
  of the run, are no longer printed beside qory's.
- `gateway.server.access_key` and `gateway.server.secret` in `forager.yaml` are refused,
  and so is `QORY_SERVER_SECRET` when `forager.yaml` has a `gateway.server` section; the refusal says to
  remove the two keys, or unset the variable, and then connect the machine as a node,
  with `qory access-key enrol` or a key generated on the node's page in Qory Apiary,
  since a server accepts no workspace access key. qory
  removes `QORY_SERVER_SECRET` from its environment with the access key's variables,
  whether or not a server is configured, and `wall.env` or `--env` naming it is refused.
  A machine that reports to a server needs its node's access key: `gateway.server.access_key_id`,
  the `gateway.server.apiary_public_key` pin and the secret.
- A run's variables follow one order, highest first: the values qory and the runtime
  fix, such as `QORY_HARNESS_HOME` and the variables of the runtime's launch
  template, Codex's `CODEX_HOME` among them, which no other source overrides, `env` in
  `qory.yaml`, a settings fragment's and a module's export included; the server's run
  configuration; `--env`; `wall.env`; the harness's defaults, `env` in `qory.yaml`, the
  `env` of `harness.launch.<runtime>`, which replaces the template's variables, and a
  settings fragment's `env`; and the shell. A value that loses is left out, and the run starts. When a value of
  `--env` loses, `qory run` says why, such as `qory run: LOG_LEVEL from --env is not
  used: apiary.example.com sets it`, `no source may set it` or `the harness sets it`.
  `--env` works without a wall; `--image`, `--mount` and the limits need one. A run
  without a wall gets none of the server's variables.
- A mount, `--mount` or `wall.mounts`, is refused before the run starts,
  `mount_contains_forager_files`, when it is, contains or lies inside this machine's qory
  configuration directory, which holds `forager.yaml`, the access key and the user
  `qory.yaml`; a file qory reads from that directory and a link takes elsewhere, where
  the last link leads; the file of a `<name>_file` setting of an integration the run
  describes, where its path leads; or one of Forager's program and temporary
  files. So is a mount that is or contains any link on the way. For a mount that is or contains the
  access key, `qory run` says `the mount <host path> contains <dir>, which holds this
  machine's access key; the agent could read the key, so the run does not start. Mount a
  narrower path`; for a link on the way, that the link `leads to one of Forager's
  files; the agent could point it elsewhere`, without the part after the semicolon for
  a read-only mount; otherwise it says the path `holds one of Forager's files; the
  agent could change it`, or `the agent could read it` for a read-only mount.
- A mount or the workspace reached through a link inside a writable mount or the
  workspace, where its path resolves outside that place, is refused before the run
  starts, `mount_through_link`: `the mount <path> is reached through the link <link>
  inside the workspace <root>, which a walled agent can change, so the run does not
  start. List the link's target itself`, or, when the path is the link itself, `the
  mount <path> is a link inside the workspace <root>, which a walled agent can change,
  so the run does not start. List the link's target itself`.
- A key `qory access-key enrol` enrols is active as soon as the server answers, and
  enrol says so: `the key is active: runs can start`. `key_limit` means the node already
  holds two keys; once an owner or administrator in Qory Apiary has revoked one, the same
  command within the code's 15 minutes succeeds. A signed 429, `rate_limited`, means the code
  was tried too often: qory keeps the key and says `the server refused the attempt: this
  code was tried too often; run the same command again later, within the code's 15
  minutes`. A 401 for a code you did not use means someone else used it: the owner or
  administrator in Qory Apiary who made the code must revoke the key it enrolled.
- `qory harness compose` takes a branch's current commit on every compose, without
  `--update`. A tag or a commit id stays pinned. Offline, it keeps the cached commit and
  warns.
- Under `extends`, `qory harness compose` says what it read from the repository's
  `qory.yaml`: a `read` row with the target, the modules, the extensions and the
  `worktree` keys it took. An `ignored` row names the keys of the file it left out, such
  as `harness.model`, `git` and `env`, and only when the file sets any. The `skipped`
  row that named the whole file is gone.
- When a path `qory` did not write stands where a link goes, the compose names the path
  relative to the checkout and says what is there: a tracked directory or file, one git
  does not track, or a link to somewhere else. When the report lists the path as
  replaced by a previous compose, the refusal says so. For a tracked, unmodified path it
  prints the `--force` command and the `git checkout --` that restores it. For any other
  path it says why `--force` refuses it and names the changed files, five at most.
- The verbs the wall runs inside a container, `qory run nest`, `relay` and `forward`,
  never look for a newer release. At a terminal there, the look runs as the container's
  root and puts a connection the agent did not make in the run's record.
- `qory run` behind a wall with no image names the page that says how to build Qory's.
- `qory run` computes the home itself, as compose does, and takes from the harness report
  no path it mounts and no fixed variable. A report that names another home is refused
  before anything starts: `the harness report <report> names the home <home>, and this
  checkout's home is <home>; a run uses only the home qory computes, so the run does not
  start. Run qory harness compose again`. With `--home` naming a composed home, the
  checkout the report beside it names has to be the one that home is composed for, else
  `the harness report <report> names the checkout <checkout>, and <home> is not that
  checkout's home; a run uses only its checkout's home, so the run does not start. Run
  qory harness compose again`. Behind a wall, `harness.home` comes from the `qory.yaml`
  in qory's configuration directory alone: another `qory.yaml`, the checkout's or one
  in a directory above it, that moves the home is refused, `<file> sets harness.home,
  and a walled run takes the home from <config file> alone, so the run does not start.
  Set harness.home in <config file>, or remove it from <file>`, with `<file>` the
  checkout's qory.yaml or the other file's path.
- `qory run --run-id` with the id of a run this checkout already has is refused as
  `the run id <id> is already used by another run; leave out --run-id, or give a new
  one`, in place of the error opening that run's `events.jsonl`, and names no record:
  the folder of that id is the other run's.
- A refusal of `forager.yaml` never prints a value of it: it names the file, the key as
  a dotted path, such as `gateway.egress.allow[1]`, with its line when the YAML decoder
  reports one, and what is wrong, such as `<file>: line <line>: wall.image is
  tagged !!int, and its value is not of that type` or `<file>: wall.helper is not an
  absolute path`. This replaces the YAML decoder's text, which quoted the value and a Go
  type, and the refusals that quoted the value. Anchors,
  aliases and merges the decoder cannot read are refused in qory's words, which name no
  anchor: `<file>: an anchor's value holds an alias of that anchor`, `<file>: its aliases
  expand to more values than qory reads`, `<file>: a merge, <<, holds a value that is
  not a mapping or a list of mappings`, and `<file>: an alias names an anchor that is not
  defined before it`. A key written twice is refused as `<file>: line
  <line>: <key> is written twice; it was first written at line <line>`, and a key that is
  a list or a mapping as `<file>: line <line>: <section> has a key that is not a name`.
  A key written as an alias is named by the alias, never by the value it stands for:
  `<file>: line <line>: key *<anchor> is an alias of a key forager.yaml does not read`.
  A mapping that merges and has a key that is a list or a mapping crashed qory in the
  YAML decoder; it is refused before it is decoded, with the same `has a key that is not
  a name`, and a crash of the decoder is refused as `<file>: the YAML decoder failed
  reading the file`.
- A `forager.yaml` that holds a second YAML document, an empty one after a trailing
  `---` included, is refused: `<file>: holds more than one YAML document; forager.yaml
  is one document, and qory would read only the first`. qory read the first document
  alone and ignored the rest without a word.
- A refusal of `gateway.server.url`, in `forager.yaml` or as the server of `qory
  access-key enrol`, shows at most its `scheme://host[:port]` and names the part that is
  wrong, such as `gateway.server.url for https://qory.example has a path: an https URL
  of a host and an optional port, or an http one to this machine, with nothing after`.
  An access key secret is caught percent-encoded and in the host too, and a URL still
  percent-encoded after 8 rounds is refused as `gateway.server.url is percent-encoded
  more than 8 times`, with the same ending.
- The agent images' Debian and Node bases come from `public.ecr.aws/docker/library`,
  Docker Hub's official images under the same tags and digests, which needs no login and
  is out of reach of Docker Hub's pull limit for anonymous users.

## [0.12.1] - 2026-09-30

### Changed

- `qory update` shows a simpler progress indicator.
- Every command's help is short: what the command does, a few examples, and a link to
  the page with the details. The details are in `docs/harness.md`, `docs/worktrees.md`
  and `docs/run.md`.
- The README says in a few lines what qory does: it builds the harness, prepares the
  worktree, and runs the agent safely. Everything else moved to those three pages.
- `docs/run.md` links `qory-github` to its own repository, qoryai/qory-github, and a
  program of your own to the integration template, qoryai/integration-template. The
  integration contract stays in qoryai/integrations.

## [0.12.0] - 2026-09-28

### Upgrading

- Needs `github.com/qoryai/runner` 0.6.0, contract `v1` revision 1 as amended in 0.6.0.

### Added

- The `integrations` section of `runner.yaml` declares the integrations a machine uses,
  each a program that speaks the integration contract of qoryai/integrations, under a key:
  `program`, an absolute path or a name on the `PATH`, `qory-<key>` when absent, and
  `settings`. `qory` runs `<program> describe`, checks the settings against the
  description, and defines the credential whose name is the key, whose adapter is
  `<program> credential --settings <json> -- ${argument}` and whose `argument` and `hosts`
  are the description's. The settings word is compact JSON, every `$` written `\u0024`, as
  the integration contract defines for a declaration. `qory` contains no table of
  integrations: Qory's own `qory-github` and a program of yours are found and set up the
  same way. `qory run` describes the integrations the run's policy selects, every one when
  the server supplies the policy, and prints each program it found; `qory config`
  describes every one. A program runs from outside the checkout and outside every mount
  the wall makes read-write in the container, judged by where its links lead. The resolved
  program, every directory above it up to `/`, and every directory above each link on the
  way belong to root or the user running `qory`, and so does each link; other users may
  write none of them; and a group may write one when it is root's, gid 0, `wheel`,
  `admin`, or the owner's primary group when that group has the owner's name. A directory
  root owns with the sticky bit set keeps the rule, so `/tmp`, `/nix/store`, a default
  Homebrew install and a user private group's `~/go/bin` keep it. On a machine whose
  `PATH` is not its owner's alone, set `program` to each program's absolute path. `describe`
  runs in `/`, in a process group of its own that is stopped with it. A settings schema is
  draft 2020-12 and marks a secret `writeOnly` on a property of the settings themselves; a
  value of a secret is refused, since the settings go on a command line, and its
  `<name>_file` defines the path of the file that contains it. A name the `credentials`
  section defines itself is the section's: `qory run` and `qory config` print this, and
  `qory config` alone describes that integration. A program that describes nothing within
  10 seconds, settings its description refuses, and an integration that plays no role
  `qory` expands stop the run before it starts, with the program's own line.
- What the runner reports at 0.6.0, in a run's record and in the events the server
  receives: `request_id`, the proxy's own id of the request, and `status`, the status the
  host returned, when it returned one, on every `dev.qory.run.egress` that is one request,
  a plain one or one inside a terminated connection; and `argument`, the argument the
  policy passed, on each credential use in `dev.qory.run.policy_applied`, so the record
  lists the repositories a token was minted for.

### Changed

- A policy's credential `argument` may have up to 4096 characters, where it had 256, so
  one argument lists several repositories, `acme/shop,acme/lib`. The credential's
  `argument` pattern matches it whole.
- A wall points `AWS_CA_BUNDLE` at the run's bundle as well when `wall.ca_env` is
  absent, beside `SSL_CERT_FILE`, `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`,
  `REQUESTS_CA_BUNDLE` and `CURL_CA_BUNDLE`, so the AWS CLI and botocore trust a
  terminated host when the image's AWS configuration sets a bundle of its own.
- The README, `qory run`'s help and the harness contract describe a credential's paths
  as where its token goes, and under `enforce` as the run's whole reach on its hosts;
  under `observe` the runner sends a request to any other path there on without the
  token and records it. The README also states how `egress.paths` combines with a
  credential's paths in each mode, and that a path that could be read two ways, such as
  one with an encoded slash, is refused on these hosts in either mode; the help states
  that the proxy ends the container's TLS for a host with `egress.paths`.
- Command help, printed messages and errors, the README and the harness contract use
  plain verbs in the present tense. The meaning is unchanged; the error for an
  integration that defines nothing lists the roles it plays.
- A policy, the server's run configuration or a `--policy` file, may contain `image` and
  `tools`, as the runner's contract allows; `runner.yaml` defines no images or tools, so
  a policy that selects one stops the run before it starts, with the runner's error, and
  a run configuration the server sends during a run that selects one is refused and
  leaves the policy in force.
- IP forwarding is off in the wall's relay container, for IPv4 and IPv6, so the relay
  connects the container's network to the ordinary one only through the proxy.

### Fixed

- A request's trailer reaches the host of a terminated connection, a credential's host or
  a host with `egress.paths`, so a client that sends a checksum as a trailer sends it
  upstream.

## [0.11.0] - 2026-09-24

### Upgrading

- A `qory.yaml` or `harness.yaml` holding a YAML alias, a `*name` or a `<<: *name`
  merge, is refused with the alias's line and name, exit 2. Other readers of the file
  already refuse an alias, since a few hundred bytes of them chained can expand to
  gigabytes, and they read such a file as unreadable without saying so to its author;
  qory now fails on it where it is written. An anchor that no alias uses is still read.
  Write the value out in full where the alias stood.
- Every event the runner reports is named under `dev.qory`, where it was `ai.qory`:
  `dev.qory.run.started`, `dev.qory.run.egress`, `dev.qory.ping` and the rest. The prefix
  is the reverse-DNS name of qory.dev, the domain of the contract's identifiers, like its
  schema URLs. A receiver of your own that matched on `ai.qory.*` matches `dev.qory.*`.
  `qory run resend` of a run recorded before this release posts its events under the new
  names; the record on disk stays as it was written. The wall's containers and networks
  are labelled `dev.qory.run`, and the ones an older runner left are still reaped.
- Needs `github.com/qoryai/runner` 0.5.1, contract `v1` revision 1 as amended in 0.5.0
  and 0.5.1.

### Added

- A swarm of bees under `qory worktree add`, `qory worktree remove` and
  `qory harness compose` while they work with nothing to print, over git, a fetch or a
  configured command: three bees circling in braille on the line under the last one
  printed, once the output has been quiet for 250 ms. Every write clears it first, so a
  fast command never shows it, and the cursor is hidden while it is drawn and shown again
  when it is cleared, when the command ends and on an interrupt. It does not run off a
  terminal, with `TERM=dumb`, in CI, or under `run` and `launch`, which hand the terminal
  to another program.

### Changed

- The run configuration request carries every label of the run, the ones `--label`
  names and the two from the origin remote, where it carried `forge` and `repository`
  alone: the server decides which of them name what the run works on. A server that
  reads only those two finds them as before.

- `qory worktree remove` lets a branch go without asking when its pull request was
  merged by squash or by rebase. Such a merge writes new commits on the base, so the
  branch's own were on no remote branch once GitHub deleted it, and remove asked about
  them as if they were unpushed. The base is fetched first, and the branch's commits, or
  its whole change as one, are found on it by patch; the branch row names the commit it
  landed as. A branch with commits made after the merge is still asked about.
  `--offline` skips the fetch.

## [0.10.0] - 2026-09-21

### Upgrading

- The `webhook` section of `runner.yaml` is gone, and a file that still has it is
  refused with a message that says so. Put a `server` section in its place: `url`, the
  server's scheme and host with nothing after, `access_key`, the key the control plane
  issued this machine, and `secret`, in the file or in `QORY_SERVER_SECRET`;
  `QORY_WEBHOOK_SECRET` is not read any more, and `wall.env` and `--env` refuse the new
  name as they refused the old. At start the runner fetches the server's configuration,
  signed with the key and the secret, posts the events where it says, and takes the
  server's run configuration as the run's policy when it names one. A receiver of your
  own implements the same contract, the runner's `contracts/runner/v1` at revision 1:
  the discovery document and the events endpoint.
- `qory run --policy` is refused when a server is configured, unless `--local` keeps
  the run to the files: with a server the server's run configuration is the policy.
- `qory config` lists `runner.server.url` and `runner.server.access_key` where it listed
  `runner.webhook.*`; the secret is never listed.
- The hosts a harness declares no longer narrow the policy. The runner reports them as
  `harness_hosts` in `ai.qory.run.policy_applied`, renamed from `declared`, and `allow`
  is the policy's own list. A machine that relied on the narrowing puts the hosts in
  `egress.allow`.
- Needs `github.com/qoryai/runner` 0.4.1, which replaces the webhook with the server.

### Added

- `egress.deny` in `runner.yaml`: hosts the runtime may not reach, in `allow`'s
  grammar, denied in either mode, under `observe` as under `enforce`, whatever
  `allow` says of them. The list goes to the runner as written, `qory config` lists
  it as `runner.egress.deny`, and a run's own `--policy` keeps the file's deny list
  beside its own whatever the modes. Observe records every connection and denies
  only what `deny` names.
- The `server` section of `runner.yaml`: `url`, `access_key` and `secret`, the runner
  contract's server document, read and refused in the file's voice, and described by
  `runner.schema.json`.
- Two labels from the checkout's origin remote, unless `--label` names them: `forge`,
  the remote's host, and `repository`, its path without the leading slash and `.git`,
  so `git@github.com:acme/shop.git` is `github.com` and `acme/shop`. They go into
  `ai.qory.run.started` as every label does, and the runner asks the server for the run
  configuration by them. A checkout with no remote, or one on this machine, carries
  neither, and nothing else is read from the remote.
- What the runner reports at contract revision 1: `outcome` on every
  `ai.qory.run.egress`, `connected`, `dial_failed` or `refused`; `harness_hosts`,
  `source: fetched` with the `url` and the server's `run_configuration` digest on
  `ai.qory.run.policy_applied`, and a second `policy_applied` when the server's run
  configuration changes during a run; `contract_version` in the ping.

### Changed

- `qory run claude -- -p '…'` at a terminal runs on pipes and is recorded as not
  interactive, with no flag to say so: an argument the runtime's descriptor names as
  headless, `-p` and `--print` for Claude Code, means the runtime runs without an
  interface whoever started it, and the runner takes it as `--headless`. The
  descriptor names the arguments, not the command, since runtimes differ in how they
  say it; a runtime whose descriptor names none is on the pseudo-terminal at a terminal
  as before, and `--headless` still says so by hand. Needs `github.com/qoryai/runner`
  0.4.1.
- `qory run resend` sends the record to the server: it fetches the server's
  configuration first and posts where it says.
- The help of `qory run` and `qory run resend`, the README, the contract's runner file
  section and the security policy say server where they said webhook.

## [0.9.0] - 2026-09-19

### Upgrading

- A session no longer finds `QORY_WEBHOOK_SECRET` in its environment, and `wall.env` or
  `--env` naming it is refused. Nothing that runs in a session should have read it; a
  configuration that passed it into a container on purpose has to stop. Keep the secret
  in the environment `qory run` starts in, or in `runner.yaml`, as before.
- A runtime the runner ships no descriptor for used not to start under `qory run`. It
  now runs, recorded without the session's own events. Nothing changes for Claude Code.
- A run that uses none of what this release adds behaves as before: with no credential
  selected and no path rule, the proxy terminates no TLS and the container gets no
  authority to trust.

### Security

- `qory run` no longer passes `QORY_WEBHOOK_SECRET` into the session. Without a wall the
  session's environment was qory's own, the secret included when it was given that way,
  and a session holding it could sign batches of its own to the receiver. The variable
  is taken out, and `wall.env` and `--env` refuse its name. Behind a wall it never went
  in. GHSA-ff27-pg8g-j94q.

### Added

- `qory run --policy <file>`: one run's own policy, in the runner contract's policy
  format, for a machine that serves runs of different kinds. It narrows the `egress`
  section of `runner.yaml` and never widens it, and is refused inside the checkout or
  anything the container may write.
- `qory run --mount <path>[:ro]` and `wall.mounts`: more of the machine for a walled
  run, at its own path. A socket is refused.
- `qory run --cpus`, `--memory`, `--pids-limit`, `--shm-size`, and `wall.cpus`,
  `wall.memory`, `wall.pids_limit`, `wall.shm_size`: what the container may use.
- `qory run --run-id` and `--label key=value`: the caller's id for the run, a UUID, and
  its own names for it, reported in `ai.qory.run.started`.
- `qory run` runs any runtime the harness is composed for, not Claude Code alone. What
  it knows of one is a descriptor in the runner contract's format: the runner's own,
  Claude Code's today, or `<runtime>.yaml` under `runtimes` in the user's configuration
  directory, which describes a runtime the runner ships nothing for: what its output
  means, and in a `stop` section which signal asks it to leave. A runtime with neither
  runs bare: the run, its log and its egress are recorded, the session's events are not.
  Before, a runtime without a descriptor did not start.
- `qory run --timeout`, `--stop-signal` and `--stop-grace`, and `run.timeout`,
  `run.stop_signal` and `run.stop_grace` in `runner.yaml`: a runtime still running at the
  limit is stopped, `ai.qory.run.exited` carries `reason: timeout`, and the exit status
  is 124. Whenever the runner stops the runtime it sends the stop signal, SIGTERM unless
  named, and SIGKILL after the grace, 10s unless named. A runtime may close its session
  on one signal and drop it on another, so the signal is one of SIGTERM, SIGINT, SIGHUP,
  SIGQUIT, SIGUSR1 and SIGUSR2.
- Credentials the agent never holds. The `credentials` section of `runner.yaml` defines
  what the machine has: a token from `env`, from a `file`, or from an `adapter`, a
  program of yours that knows one kind of host and prints the token with the hosts, the
  scheme and the paths it is for. A run's policy selects among them by name, with an
  argument for an adapter. Behind a wall the runner keeps each outside the container,
  its proxy sets it on the requests to its hosts, and the container gets placeholders.
  Of a host with paths the run reaches those and no other; `egress.paths` in a policy
  does the same with no credential. `wall.ca_env` names the variables that point the
  container at the authorities it trusts.
- `qory run resend <run-id>`: a job's last step. It sends the webhook what it has not
  accepted of a finished run's record, closes a record a runner that died left without
  `ai.qory.run.exited`, with `reason: runner_lost`, and removes the containers and
  networks that run's wall left. A run still going is refused.
- Needs `github.com/qoryai/runner` 0.3.0, which adds the limit, the labels, the
  container's limits, the policy's narrowing, credentials held outside the container,
  path rules, the resend and the runtime interface.

## [0.8.0] - 2026-09-17

### Upgrading

- `worktree.base` and `--base` naming a branch the remote holds now start new work from
  the remote's copy, `<remote>/<branch>`, where they read the local branch before. A
  branch recorded from here on has `branch.<name>.qory-base` set to that ref. Write
  `heads/<branch>` to keep starting from the local branch.

### Added

- The report carries the repository's base branch as `worktree.base`: the `branch` a
  pull request targets, the `ref` a diff or a merge reads, and the `source` that named
  it, the file that set `worktree.base`, `remote HEAD` or `checkout`. It is resolved
  from the refs already fetched, so a compose reaches no remote for it, and
  `qory harness inspect` prints it as `base branch`. `worktree.base` is documented as
  the repository's base branch, with `qory worktree add` as one reader of it.

### Changed

- `qory update` of a `go install` build fetches the release's module first, and the
  finished step stays on the screen as `downloaded qory <version>`, above `built qory
  <version>`. It was one step, which landed as built alone.

### Fixed

- `worktree.base` naming a branch that was never checked out, a base branch other than
  the remote's HEAD branch in a fresh clone, was refused as `not a branch, tag or commit
  of this repository`. It is read on the remote now, the way the default base is.

## [0.7.0] - 2026-09-17

### Added

- `qory run --wall docker --image <image>` starts the runtime in a container with no
  route out except to the runner's proxy, so a program that ignores the proxy reaches
  nothing instead of going unseen. The container sees the checkout and the composed
  home, at their own paths, and of the environment only the launch template's variables
  and the ones `--env` names. `--wall none` runs once without a configured wall.
- The `wall` section of `runner.yaml`: `adapter`, `image`, `env`, `user`, `command` and
  `helper`, with the same meaning as the flags, for every run on the machine;
  `qory config` lists it under `runner.wall.`, and `runner.schema.json` describes it.
- Inside the container the relay and the hook forwarder are qory's own static Linux
  build, mounted read-only: the running binary on Linux, `wall.helper` elsewhere. The
  hidden `qory run relay` is the mode the relay's container runs.

### Upgrading

- Needs `github.com/qoryai/runner` 0.2.0, which adds the wall. A run without a wall does
  what it did.

## [0.6.0] - 2026-09-17

### Added

- `qory update` shows a progress indicator while it downloads or builds the release.

### Fixed

- `qory update` no longer cuts a release download off after three seconds.

### Changed

- `extensions`, in a `qory-stack.yaml` and in a checkout's `harness` section, takes a
  value of any shape under each key: a scalar, a list, or a map of any depth. It was one
  map per namespace, so `sweep_floor: 40` directly under `extensions` failed to decode.
  The report carries the block as written, and `qory harness inspect` prints one row per
  key, a map's keys one level down as `key.sub`, which is what a namespaced block printed
  before. A key with no value is carried as null and no longer refused. Both schemas
  drop the object constraint on the values.
- A checkout that extends a stack may set an extension key the base sets: its value
  replaces the base's whole, and the keys it leaves alone stay the base's. It was
  refused with `extensions.<namespace> is the base stack's`. Nothing under a key is
  merged.

### Upgrading

- Nothing to change: a block written one map per namespace reads, reports and prints as
  it did. A reader of the report's `extensions` that assumed every value is an object
  now meets whatever the stack wrote there.

## [0.5.0] - 2026-09-16

### Added

- `qory run` starts a runtime on the composed harness through the session runner of
  [`github.com/qoryai/runner`](https://github.com/qoryai/runner): the launch spec is the
  one `qory harness launch` prints, with the arguments after `--` appended; every
  connection the runtime makes goes through a loopback proxy and is recorded. What the
  runner does on a machine is `runner.yaml` beside the user's `qory.yaml`, and nowhere
  else: its `egress` section is the policy, which in enforce mode decides what is denied,
  and its `webhook` section is where every event is posted as well, the secret there or
  in `QORY_WEBHOOK_SECRET`. The session's bytes, the runner's observations and the
  runtime's own reports are written as CloudEvents to `.qory/runs/<id>/events.jsonl`
  beside `output.log`; `--local` keeps to the files when a webhook is configured. `qory
  config` lists the file's values under `runner.`. At a terminal the session runs on a pseudo-terminal;
  `--headless` or no terminal runs it on pipes. The exit status is the runtime's. The
  hidden `qory run forward` is the hook command the runner installs into a copy of the
  runtime's settings, so a session needs nothing on the machine beyond `qory`.
- A module declares the hosts its skills, hooks and servers reach under `egress` in
  `qory-module.yaml`, a lower-case name or a `*.` suffix, in the grammar the runner
  contract gives a policy's allow list. The compose unions the declarations into the
  report's `egress`, each host with the modules that declared it, and adds the runtime's
  own endpoint under the runtime's name when any module declares; `qory harness inspect`
  shows the union. `qory run` hands it to the runner, which keeps the declared hosts the
  policy covers, so the policy is the ceiling and a declaration only lowers it. A harness
  in which no module declares hands over nothing and the policy's list stands. `egress`
  is a new manifest key, refused by a 0.4.4 binary as unknown; a stack shipping a module
  that declares states `qory: ">=0.5.0"`.

- `extending.target` in a stack: the runtimes and the models the stack is written for,
  `runtime` and `model`, each one name or a list, one of the two at least. The target a
  checkout resolves, whichever of the document, the configuration and the flags set it,
  is held to it under `extends` and `-f` alike, and before `--dry-run` stops: a runtime
  outside the list is refused, `runtime <r> is not one the base stack <name>@<pin> is
  written for; runtimes: <list>`, and where models are listed the target names one of
  them, or is refused with `the target names no model, and the base stack <name>@<pin>
  is written for one of these; models: <list>`. A stack without the block accepts every
  target.

### Changed

- A `qory-stack.yaml` carries no `target`, and one that does is refused: `target is not
  a stack's; a stack is delivered to be extended, and the checkout extending it sets
  target under harness, beside extends`. The `harness` section of a checkout's
  `qory.yaml` sets `target` beside `extends`, the runtime and model it composes the
  base for, where before the base's target was the checkout's and a `target` beside
  `extends` was refused.
- The target of a compose on a base is the document's, then the machine's
  `harness.runtime` and `harness.model` over it, then `--runtime` and `--model` over
  those. The two base checks are gone, the one refusing a runtime the base did not
  render for and the one refusing a model beside the base's; what bounds the target now
  is the base's `extending.target`, when it states one. A compose on a base with no
  runtime from the document, the configuration or `--runtime` is refused with
  `target.runtime is required; the base stack <name>@<pin> carries no target, so the
  document sets one beside extends, or the configuration or --runtime does`.
- `qory harness compose -f <stack>` in a checkout whose root holds a document keeps the
  document's `target`, as `extends` does. Before, a document that set one was taken for
  the repository's own stack and refused beside `-f`.
- A stack's `qory` range is joined with the `qory` key of the `qory.yaml`, or
  `harness.yaml`, at the root of the repository the stack sits in, read whenever the
  stack file is read: under `extends`, under `-f` and alone. A repository delivering
  stacks states its floor once, and a stack naming no key is held to the repository's.

### Upgrading

- A 0.4.x qory refuses `target` beside `extends`, and 0.5.0 refuses `target` on a
  stack, so the three land together: the stack edit that drops its `target`, one
  `target` line in every repository extending it, and the runner's upgrade. A stack
  delivered for 0.5.0 states `qory: ">=0.5.0"`, so an earlier qory is told which it
  needs instead of refusing the file.
- A stack that states `extending.target.model` makes the model required: a checkout
  naming none is refused, since it would run whatever the runtime defaults to. A stack
  that means to keep a fleet on one model lists it; one that leaves the model to the
  checkout names `runtime` alone, or no block.
- A repository delivering stacks may state `qory: ">=0.5.0"` once, at its root, and
  drop the key from each stack; every stack it delivers is held to the root's range
  beside its own.
- A self-test that composed a stack with `-f` into a checkout holding no document, and
  took the runtime from the stack's target, now passes `--runtime` and `--model`, or
  composes once per runtime the stack allows.

## [0.4.4] - 2026-09-16

### Added

- A document names an entry it dispatches by a reference, `${qory:agents/<name>}`,
  `${qory:skills/<name>}` or `${qory:commands/<name>}`, and the compose resolves it to
  the name the session registers the entry under, which the module cannot know: a
  program that loads the harness as a plugin puts its own name before every agent,
  skill and command, `harness:reviewer`, where the checkout's links and most launch
  paths register the name as written. A reference is read in an agent, a command, an
  output style, `AGENTS.md` and every `.md` file under a skill. It is a requirement: an
  entry needs no `requires` line for what its documents reference, an `only` follows it
  within the module, and a reference nothing composed answers to fails the compose,
  `module core: skill deploy references agent coder, which no module ships and the stack
  does not bind`. A reference resolves within the stack's composed entries and its
  bindings alone; it never brings in a module the stack did not list.
- A reference may name a role, a name no entry has, and the stack binds it under `bind`
  to the entry that fills it: `agents/coder: rails-coder`. One core module then serves
  every product stack, each binding the role to its own agent. A binding to an entry
  that is not composed, and a role whose name an entry has, fail the compose; every
  failure of a binding, a requirement or a reference comes at once, one per line, so
  one compose names every site there is to fix. A checkout extending a stack adds to
  the base's bindings and may rebind a role of the base's. The report carries the
  bindings and each entry's references, and `qory harness inspect` prints them.
- The composed tree resolves each reference for the path it stands on. An entry with
  none is a link as before; one with a reference is a written copy, a skill a real
  directory holding a link per file without a reference, so the module's files stay live
  wherever nothing had to change. The shared root, every checkout link and every launch
  path but one resolve to the bare name; the `claude` plugin resolves to
  `harness:<name>`.
- The instructions a launch path reads end with the names the session registers, per
  kind, and each bound role as the entry it is bound to, derived from the same resolver
  as the documents, so a session that meets an unmarked name in prose knows the
  registered one. For claude they are written to `claude/launch/CLAUDE.md`, which the
  launch line appends to the system prompt, while the checkout's `.claude/CLAUDE.md`
  keeps the bare names its `.claude/agents` register; for codex they end the home's
  `AGENTS.md`, which says the names are the modules'. A compose with no agent, skill or
  command says nothing.
- `qory harness launch --json` carries `addresses`, the registered names per kind for
  that launch, roles included, and `--address <kind>/<name>` prints one of them alone,
  so a launcher builds its first prompt from an entry point whichever runtime it
  starts.

### Upgrading

- `${qory:` followed by anything but `agents/<name>`, `skills/<name>` or
  `commands/<name>` and `}` now fails the compose in a document; a module that carried
  the text for another reason renames it.
- The claude launch line appends `${dir}/launch/CLAUDE.md` in place of
  `${dir}/CLAUDE.md`. A `harness.launch.claude` override naming the old file keeps
  working and gets the bare names without the roster; drop the override, or name the
  new file, for the plugin's.
- `bind` is a new stack key, refused by a 0.4.3 binary as unknown. A stack that binds a
  role states `qory: ">=0.4.4"`.

## [0.4.3] - 2026-09-16

### Fixed

- A session started from the claude launch line had every skill and no agent. The
  plugin the compose renders at `claude/plugin` linked its agents the way it links
  everything else, and Claude Code passes over a link in a plugin's `agents/` where it
  follows one in a plugin's `skills/` and in a checkout's `.claude/agents`. The agents
  are now copied into the plugin and register as `harness:<name>`; the launch line, the
  layout and the checkout's links are as they were. A stack delivered for launching
  claude states `qory: ">=0.4.3"`, so an earlier qory refuses it instead of composing
  a roster the session never sees.

## [0.4.2] - 2026-09-15

### Added

- The harness can be composed outside the checkout, into a directory the process that
  composes it owns: `qory harness compose --home <dir>`, or `harness.home` in the
  machine's `qory.yaml`, puts the tree and its report under the directory, one home per
  checkout and per worktree, and writes nothing into the checkout: no link, no `.qory`,
  no exclude line. A tracked path at a link's name is then no collision, `git clean -x`
  deletes nothing of qory's, and a pull is an ordinary pull. `inspect`, `remove` and
  `--check` take `--home` too and find the checkout through the report, so they run from
  either side. `harness.links: none`, or `--no-links`, keeps the checkout untouched with
  the home under `.qory` as well.
- `qory harness launch --runtime <name>` prints the command that starts a runtime's
  program on the composed home, wherever it is, from a launch template each runtime
  ships: for claude `--plugin-dir` for a plugin in Claude Code's own layout that the
  compose renders at `claude/plugin`, `--settings` for the permissions, hooks,
  environment and model, `--mcp-config` for the servers, `--append-system-prompt-file`
  for the instructions, and `--setting-sources user` so no `.claude` of the checkout or
  of a directory above it is read; for cursor the same plugin with the hooks and servers
  copied in; for copilot `--add-dir` on a rendered workspace and
  `--additional-mcp-config`; for codex `CODEX_HOME`, with the skills and instructions
  rendered into the directory; for opencode `OPENCODE_CONFIG_DIR`; for amp
  `--settings-file`; for gemini `GEMINI_CLI_SYSTEM_SETTINGS_PATH`. A launcher evals the
  line and knows nothing of the layout; `--json` prints the command, arguments and
  variables as one object. `harness.launch.<runtime>` in `qory.yaml` puts a command,
  arguments or variables in place of the runtime's own, field by field, so a program
  whose flags move is followed without a new qory. goose and any read their harness
  through the links alone, and `launch` says so.
- copilot has a place for MCP servers now, `copilot/mcp.json` for a launch, so the kind
  is no longer skipped for it.
- `qory worktree add` composes a worktree into its own home under `harness.home`, and
  `qory worktree remove` removes that home with the worktree; `qory worktree list` finds
  the report there.

## [0.4.1] - 2026-09-14

### Added

- `qory update` installs the newest release the way this qory was installed: `brew
  upgrade` for the cask, `go install` for a GOBIN build, and for a release binary the
  release's archive for this platform, checked against the release's checksums and
  renamed over the running binary. `--check` reports and installs nothing. A build ahead
  of the newest release is offered the release and asked; `--release` answers yes in a
  script.
- Every command looks for a newer release when its error output is a terminal and says
  so after its own output when the newest release is ahead of its version. GitHub is
  asked at most once an hour; between asks the answer is read from a file under the
  user's cache directory. `QORY_NO_UPDATE_CHECK=1` and `CI` turn the look off. A build
  from `main` between releases is told only when it is behind a release.

### Fixed

- A document declaring a retired `apiVersion`, one an earlier qory wrote for the same
  format, was refused with exit 2. It is now read as the current version, in every
  document, and the compose prints a `retired` row per document naming the version it
  declares and the line to write.

## [0.4.0] - 2026-09-12

A harness repository publishes its stacks and modules by name, and a consumer names them
instead of their directories. A checkout's committed file carries only what is the
repository's own, its modules and its extensions, and a runner supplies the base from the
stack tree it holds, so the file names no version, ref or URL of the base, and may say
nothing of the tool that reads it.

### Upgrading

- The API group is `qory.dev`, the domain of the open format: `apiVersion:
  qory.dev/v1alpha1`. `qory setup repo` writes it, `qory version` reports it, and the
  schemas name it.
- A `qory.yaml` with an `exports` section, and a source with a `stack` or `module` key,
  are refused by a 0.3.x binary as unknown keys, exit 2. A repository that exports states
  `qory: ">=0.4.0"` on its stacks, so a 0.3.x consumer is told which qory it needs.
- A stack in a repository whose `qory.yaml` sets `exports.dir` reads a module named
  without a source under that modules directory, `<dir>/modules/<name>`, instead of
  `modules/<name>` at the root. A repository without the key reads as before.
- `qory worktree remove` deletes the branch by default. `--keep-branch` keeps it for one
  remove, and `worktree.branch: keep` in your `qory.yaml` keeps it always. `--force` now
  covers uncommitted changes alone; a branch with commits nothing else holds is asked
  about, or answered by `--keep-branch` or `--delete-branch`.
- `qory harness compose -f <stack>` in a checkout whose `qory.yaml` holds a document, a
  `harness` section naming modules, a stack to extend or extensions, composes the
  document on that stack as its base. Before, the flag composed the stack alone and the
  document was dropped without a word. A document holding its own stack, a `target`, is
  refused beside `-f` with exit 2; compose it without the flag.
- `qory worktree add` fetches the remote before every add, so a new branch starts at the
  remote's tip and a branch pushed from another machine is tracked instead of cut anew.
  `--fetch` is gone; `--offline` skips the fetch and goes on with the refs already there.
  A fetch that fails stops the add and names `--offline`; `git.timeout` bounds it.
- `-v, --verbose` is a flag of every command, in place of the one `qory harness compose`
  owned. `qory harness compose -v` reads as before.
- What a `worktree.run.add` or `worktree.run.remove` command prints is shown with
  `--verbose`, and otherwise only when the command fails, as part of the error.

### Added

- An `exports` section in a repository's `qory.yaml`: the `stacks` and `modules` it
  publishes, each a name that is one directory under `stacks/` or `modules/`, and `dir`,
  where those two directories are, as one directory holding both or a map naming each.
  `qory config` prints it, and every command that reads the configuration refuses a
  listed export whose directory holds no document, naming it.
- `stack` on `extends` and `module` on a module's source, beside `git` and `ref` or the
  `path` of the repository on disk: the export's directory is read from the
  repository's `exports` section, so the publisher's layout is its own. An export the
  repository does not list is refused with what it does export. The report writes an
  export as `<url>#<ref> stack <name>` or `<url>#<ref> module <name>`.
- `--base` on `qory worktree add` moves a branch that already exists: a branch with no
  commits of its own is reset onto the base, one with commits has them rebased onto it,
  after a question or at once with `--rebase`. The base a branch was cut from is recorded
  in its git config as `branch.<name>.qory-base`.
- `--branch` and `--pr` on `qory worktree add` attach the worktree to a branch of the
  remote or to a pull request: the branch is fetched, checked out under its own name and
  set to track the remote's, and a name given beside the flag names the worktree. A
  pull request's head is found among the refs the remote publishes, with no hosting API:
  GitHub, Forgejo, GitLab and Bitbucket Server out of the box, any other host through
  `worktree.pr` in `qory.yaml`. A head that no branch of the remote holds, a fork's, is
  checked out as `pr-<n>` and pulled from its ref.
- `worktree.branch` in `qory.yaml`, `delete` or `keep`: what a remove does with the
  branch. `qory config` shows it and `qory setup machine` writes it.
- `qory worktree remove` tells a branch that holds nothing of its own, which goes
  quietly, from one holding commits no remote branch, the main checkout or its base
  holds, which is asked about: push it and delete, keep it, delete it anyway, or stop.
  Without a terminal the question is an error naming the flags.
- `-f <stack>` names the base of the checkout's own document, as if the document had
  named the stack's directory under `extends`: the base's modules come first and closed,
  the document's modules append, extensions merge by namespace, and the collision rules
  are those of `extends`. What the document itself names under `extends` is not read and
  not fetched. The compose prints `base <file>  (named by -f)`, or `(named by -f, in
  place of extends <source>)`, and the report records the base with the stack
  directory's path relative to the document and the pin `working-tree`. A checkout
  without a document composes the stack alone, as before, and `-f` naming a `qory.yaml`
  or `harness.yaml` still composes that document itself. `qory worktree add -f <stack>`
  composes the new worktree the same way, so a runner adds and composes in one call.
- `harness.yaml` as a second name for `qory.yaml`, read exactly as `qory.yaml` at every
  level: the user's directory, the ancestor directories, the checkout root; by the
  configuration walk, by stack discovery, and by `-f`. A directory holds one of the two
  names, never both, and both is refused. `qory setup repo` writes under the name the
  directory already uses, and an unknown key is reported under the file's own name.
- `apiVersion` is optional in `qory.yaml` and `harness.yaml`: a file leaving it out is
  read as `qory.dev/v1alpha1`, the newest format this qory reads, and a wrong value is
  still refused. A delivered file, `qory-stack.yaml` or `qory-module.yaml`, carries it
  as before.
- A document may leave `extends` out when `-f` supplies the base, and a document that
  extends a stack may name no modules, carrying its extensions alone. A document with
  neither `target` nor `extends`, composed with no base from `-f`, is refused with exit 2
  and the message says what the section holds instead. A `harness` section with only
  the machine's keys is still not a document.
- `{from: <path>, to: <path>}` as an entry of `worktree.link` and `worktree.copy`, beside
  a path inside the checkout: `from` anywhere on the machine, absolute or under `~`, `to`
  the path in the worktree. Meant for the user's `qory.yaml` in `~/.config/qory`, so a
  machine's own path never lands in the committed file. A `from` that is not there is
  reported as missing; a destination already in the worktree, a dangling link too, is kept.
- `--verbose` on `qory worktree add` and `remove` prints each git command as it runs,
  and remove prints how the branch's own commits were counted; `qory worktree list -v`
  adds the path of each composed worktree's report.
- `QORY_BASE`, the branch's recorded base, in the environment of `worktree.run.add` and
  `worktree.run.remove`, beside `QORY_WORKTREE`, `QORY_MAIN` and `QORY_BRANCH`.

### Changed

- `qory worktree add` on a worktree already there says `already there` instead of
  `reused`, and `you are in it` on the path row when you stand in that worktree.
- The message for a checkout with nothing to compose names both file names: no
  `qory-stack.yaml`, and no `qory.yaml` or `harness.yaml` whose harness section names
  modules or a stack to extend.

### Fixed

- `qory worktree add --base <ref>` on a branch that already existed silently ignored the
  base, even one that named nothing. The base is checked before anything else, on every
  path.
- `worktree.branch` was missing from `config.schema.json` and the configuration reference.

## [0.3.0] - 2026-09-11

A document states the qory it is written for, a compose can be checked against the home
it wrote, and a stack may take part of a module, with what every entry requires declared
by the module that ships it.

### Upgrading

- A stack or a `qory.yaml` with a `qory` key is refused by a 0.2.x binary as an unknown
  key, exit 2. Upgrade every machine before a delivered stack gains the key.
- A `qory-stack.yaml` at a repository root without an `extending` block is refused. Move
  its target and modules under `harness` in `qory.yaml`; `qory setup repo` writes one.
- `qory version` prints the number without a `v` from every kind of build. A script that
  read the `v` reads `qory version --json` instead.
- The instructions land at `.claude/CLAUDE.md` for Claude Code and at `AGENTS.md` in the
  home. A root `AGENTS.md` exists only for a runtime that reads one; add `any` to
  `target.runtime` to get the link at the root.

### Added

- A `qory` key on `qory-stack.yaml` and on `qory.yaml`: the qory versions the document
  is written for, as comparators such as `>=0.3.0 <0.4.0`. Compose and worktree add check
  every document they read before anything is fetched or written and exit 5 outside the
  range, naming the file, the version and the range. A delivered stack states its minimum
  once, and every repository extending it inherits the range, so upgrading qory on the
  runners changes no consumer's file. A build from source between tags has no version to
  compare; it composes and prints one row saying the range was not checked.
- `qory version --json`: version, commit, dirty, source (`release` for a release build,
  `source` for a `go install` or `go build`), the harness format and the report version.
  The `source` field is how an installer leaves a developer's own build alone.
- The report records the qory that wrote it, `version`, `commit` and `source`, so a
  runner's report and a laptop's can be compared.
- `qory harness compose --check` renders again into a scratch directory, compares it
  with the home, and exits 6 naming each path that differs, or saying nothing is
  composed. It writes nothing. The merged outputs are generated copies, so an edit to a
  module's instruction section leaves the composed one stale until the next compose, and
  a CI job runs `--check` as the gate for that.
- `only` on a stack module, and `exclude` extended to the same keys: the seven entry
  kinds with names, `instructions: true`, and `settings` and `env` as `true` or a list.
  Under `exclude` a named thing is left out. Under `only` a named thing is composed,
  together with what it requires from the module, and nothing else:

  ```yaml
  - name: ops
    only: {skills: [deploy]}          # deploy, the command it runs, the agent it calls
    exclude: {agents: [reviewer]}     # that agent comes from another module instead
  ```

  The report lists every entry and part a block left out, and marks each pulled entry
  with the entry that required it. Two modules contributing one entry stays a collision.
- `requires` in the module manifest, one statement per entry, declares what an entry
  needs composed beside it:

  ```yaml
  requires:
    - skill: deploy
      commands: [ship]
      agents: [reviewer]
  ```

  A composed entry whose requirement is not composed is refused: `module ops: skill
  deploy requires command ship, which module ops leaves out`, or `which no module ships`.
- Exit statuses 5, a document's `qory` key excludes the running qory, and 6, `--check`
  found the home behind the stack and modules.
- A README section on the composed tree and the tools that have to follow its links:
  `find -L`, BSD versus GNU `grep -R`, `rg --follow`.
- This changelog, and a release workflow that takes a release's section from it as the
  release body and refuses a tag whose version has no section.

### Changed

- A root `qory-stack.yaml` with no `extending` block is refused with the place a
  repository's own stack goes. The same file through `-f`, in an ancestor directory, or
  through `extends` reads as before. The hello example is a `qory.yaml` now, with the
  worktree section shown as a comment.
- `qory version` prints `0.3.0`, without the `v`, from a release and from a source build
  alike.

### Fixed

- A `+dirty` suffix on a version Go stamped into a source build was not recognised and
  printed as a version.

## [0.2.1] - 2026-09-11

### Fixed

- Every worktree of a repository shares one `.git/info/exclude`, and `qory harness
  remove` in one worktree dropped the lines every sibling's composed tree still relied
  on, which showed up as hundreds of untracked files. A line is kept while another
  worktree still has something at the path it names.

## [0.2.0] - 2026-09-10

### Added

- `qory.yaml`: the repository's own document at its root, holding its stack under
  `harness` or the stack it extends, and the machine's in `~/.config/qory` and the
  checkout's ancestors.
- A closed base stack with an `extending` block that says what an appended module may
  add; `extends` in a checkout's `qory.yaml`.
- Git sources pinned by commit in the report, the `mcp` kind with one server per file,
  real runtime directories with one link per entry, `--force`, module links, exported
  variables, and `extensions` carried into the report verbatim.
- `qory worktree add`, `remove` and `list`, and `qory setup shell`.
- `qory harness init` makes a git repository where there is none.

### Changed

- A layer is a module and a profile is a stack. The compose document is `qory-stack.yaml`
  for a delivered stack and the `harness` section of `qory.yaml` for a repository's own.

## [0.1.0] - 2026-09-10

The first release: a stack of modules composed into one tree, linked into the checkout
and kept out of git, with a report naming the module of every entry and a refusal when
two modules provide the same one.

[Unreleased]: https://github.com/qoryai/qory/compare/v0.13.0...HEAD
[0.13.0]: https://github.com/qoryai/qory/compare/v0.12.1...v0.13.0
[0.12.1]: https://github.com/qoryai/qory/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/qoryai/qory/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/qoryai/qory/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/qoryai/qory/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/qoryai/qory/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/qoryai/qory/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/qoryai/qory/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/qoryai/qory/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/qoryai/qory/compare/v0.4.4...v0.5.0
[0.4.4]: https://github.com/qoryai/qory/compare/v0.4.3...v0.4.4
[0.4.3]: https://github.com/qoryai/qory/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/qoryai/qory/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/qoryai/qory/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/qoryai/qory/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/qoryai/qory/compare/v0.2.1...v0.3.0
[0.2.1]: https://github.com/qoryai/qory/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/qoryai/qory/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/qoryai/qory/releases/tag/v0.1.0
