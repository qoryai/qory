# Running a session

`qory run` composes your agent's harness, then starts the agent on it, inside the
session of [Forager](https://github.com/qoryai/forager). Every connection the agent makes
goes through a proxy on your machine, Forager's gateway. The session is recorded.

This page covers a session on your machine. To start with an example, go to
[Try it](#try-it-the-hello-example). Settings, runtimes, node pools, checks and more are on
[the other pages](#the-other-pages).

## What `qory run` does

It composes the harness as `qory harness compose` does, then starts the same launch as
`qory harness launch` (see [the harness](harness.md)). Two things are added:

- Every connection the runtime makes goes through a proxy on your machine, and is
  recorded.
- The session is written as events, beside its output. The events hold the session's
  output, what Forager observes, and what the runtime reports itself.

```sh
qory run                              # the stack's runtime, at your terminal
qory run claude -- -p "Reply pong"    # one headless turn; arguments after -- go to the runtime
```

`qory run` opens the run at its gateway, then composes into the home `qory harness
compose` writes, before the agent starts, and prints one line on stderr when it is done,
such as `qory run: composed 42 entries from 3 modules for claude`. `-f`/`--file`,
`--model`, `--effort`, `--tier` and `--tier-effort` mean what they mean on `qory harness compose`, and so do
`qory.yaml` and `harness.yaml`. A compose that fails stops the run before the agent
starts, with the exit status of `qory harness compose`. The run's record shows that the
run failed before a session started, with `no_session` or another end code, and qory prints
the path of the run's record after the error line. If the compose passes and the runtime's
program cannot be installed, the end code is `runtime_install_failed` (see [The runtime's
program](run-runtimes.md#the-runtimes-program)). A run from a run code can also stop right
after the compose, such as with `workflow_not_in_harness` (see
[What the run takes from the response](run-code.md#what-the-run-takes-from-the-response)), with
`read_needs_wall` or `read_needs_setup_outside` (see [Read workflows](run-reviews.md#read-workflows)), or
with `write_needs_wall` for a run that may write and has no wall. A read run whose setup
container was not removed stops after the setup and closes with `read_needs_setup_removed`.

A run that Qory Apiary started, with a run code or a run key, shows the cause of a failed
compose without the fix, since each member of the workspace reads it on the run page. On
your machine, `qory run` prints both:

```text
Correct the YAML syntax of the file.
  Line 1: did not find expected node content.
  The file is qory-module.yaml.
```

The same stop of a run from a run code whose harness is hidden:

```text
the workspace's harness: Line 1: did not find expected node content.
  The file is qory-module.yaml in the module tools; the code is used
```

Such a run closes with `harness_invalid` when the harness has a mistake, exit 2 or a
collision, and when the source's host or the run's stack proxy returned an error that a new
try does not change: no access, no such repository, or a host that no list of stack hosts
contains. It closes with `no_session` when the source's host did not answer, when the run's
stack proxy returned 407, and for an error of the machine, such as a full disk. A run that
you start on a machine with `gateway.server.via` closes with the same codes, and prints the
fix.

In a folder that is not a git working tree, `qory run` starts only with the home outside the
folder, as `qory harness compose` composes only then.

A run that stops on one of qory run's own lines before a session joins also records the
stop as a failed step of kind `host`, `start session <n>`, before the close. The step's log
has the lines qory prints on stderr, without `; the code is used`, so the run's record holds
the cause that `no_session` cannot. A stop inside a step, such as the fetch, the compose, the
image fetch or a setup command, has its line or its output in that step's log and gets no
further step.

A walled run, and any run with a run key, writes no harness into the folder it runs in. The harness goes into
a home under `qory/homes` in your cache directory: `~/.cache/qory/homes/<name>-<hash>` on
Linux, or `$XDG_CACHE_HOME/qory/homes/<name>-<hash>` when that is set, and
`~/Library/Caches/qory/homes/<name>-<hash>` on macOS. A run with a run key or a run code, and a
walled run, with no `--home` or `harness.home`, composes into `runs/<name>-<hash>/<run id>` under
`qory/homes`, a home for that run alone. A relative `HOME` counts from the folder you run `qory` in,
so the home is an absolute path; on Linux, a relative `XDG_CACHE_HOME` stops the run. A second run of the
checkout leaves the first run's home as it is, and so do `qory harness compose`, `qory run` and
`qory harness remove` with `--home` set to `qory/homes`, which use `<name>-<hash>` there. `qory`
removes that home when the run ends, also after a
stop and when the run's copy stays. Its harness report stays per checkout, at
`runs/<name>-<hash>-report.json`, so a module keeps its pin between runs: the first run takes each
module's commit, and later runs read the report. `--home`, or `harness.home` in your
`qory.yaml`, sets another folder outside, and that home stays after the run. The compose writes nothing into the folder: no
`.qory/harness`, no link and no line in `.git/info/exclude`, in a folder that is not a
git working tree as well. A home inside the folder stops the run with exit 2, behind a
wall or not, before the run opens and before anything is written:

```text
set --home to a folder outside /work/app: /work/app/.qory/harness is inside /work/app, and a walled run or a run with a run key writes no harness into the folder it runs in
```

qory sets the modes of the home at each compose, whatever your umask is: every folder in the
home is 0755, a file that its owner may run is 0755, and every other file is 0644. The agent,
the push checks, and the scope checks of a walled run read the home as qory's uid. A link in
the home keeps the mode of what it leads to. qory sets modes inside the home only, and leaves
the folders above it as they are.

In the home's settings, `$QORY_HARNESS_HOME` becomes the home's path and `$QORY_NODE` the
path of `node`: `/usr/local/bin/node` behind a wall, the `node` on your `PATH` without one.
Behind a wall, qory's prebuild links `/usr/local/bin/node` to the image's node, or puts
node there when the image has none.
A `wall.image` needs node at `/usr/local/bin/node`.
Both are replaced in a hook's `command` and in each element of its `args`. A run with no
wall whose settings have `$QORY_NODE` stops at the compose when `node` is not on your
`PATH`.

A home that is not for one run alone is held for the run's life: your unwalled run's
`.qory/harness`, and the home of a walled run with `--home` or `harness.home`. Before it
redeems a run code or composes, `qory run` takes a lock on the file `<home>.lock` beside the
home, such as `.qory/harness.lock`. While a run holds the lock, the file contains the run's id,
`qory`'s process id and the start time. After the run releases the lock, the file stays and is
empty. A home in the checkout is kept out of git first, so the lock file shows as no untracked
file. A second run of that home stops with exit 1 before it redeems its run code, so the code
stays unused, and before it composes, since its compose would replace the first run's home and
its end would remove the first run's copy of `inputs.json`. `qory harness compose` and
`qory harness remove` take the same lock and stop with the same lines. `qory harness remove`
keeps the lock file, `.qory/harness.lock` for a home in the checkout, with its line in
`.git/info/exclude`, and removes everything else, since a run that opened the file before the
remove would lock the old file while a new run locked a new one:

```text
Wait for the run that uses this home to end, or set another --home or harness.home.
Run 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d, pid 4242, started 2026-11-16T10:00:00Z uses the home /work/app/.qory/harness
```

A walled run that holds the lock writes its id to the file `<home>.run` beside the lock file,
such as `<name>-<hash>.run` in the folder that `--home` sets, once the id is known: at once, or
after a run code is redeemed. The run removes the file when it ends. If `qory run` is killed,
the file stays, and so do the containers and networks of the run's wall. The next `qory run`
of that home, walled or not, takes the lock, then removes the containers and networks with
the label `dev.qory.run=<run-id>` of the id in the file, as `qory run resend` does, and
removes the file. It removes them with the wall of that next run, else with the command of
`wall` in `forager.yaml`. When it removed any, it prints one line:

```text
qory run: removed 3 containers and networks that the earlier run 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d left
```

If the removal fails, the run prints the line below, removes the file and goes on:

```text
qory run: remove the containers and networks with the label dev.qory.run=<run-id>: the removal of what that earlier run left failed: <error>
```

The next run removes nothing and keeps the file in two cases. With no wall and no `wall` in
`forager.yaml`, it has no command to remove them with, so a later run with a wall removes
them. While another run with the same id is running, in another home, the containers of that
run have the same label; a walled next run then replaces the file with its id. A file that
does not contain one run id, a folder or a link at its path is removed, and the run removes
no container for it.

A run with a home for that run alone takes no lock and writes no such file. After such a run
is killed, its containers and networks stay until you remove those that
`docker ps --all --filter label=dev.qory.run=<run-id>` and
`docker network ls --filter label=dev.qory.run=<run-id>` list.

A walled run gets no link in the folder, whatever `harness.links` sets, so
`harness.links: checkout` does not stop it. A run with no wall, no run key and no `--home`
follows `harness.links`. When `harness.links` is unset and the last compose at
`.qory/harness` wrote no links, as one with `--no-links` does, the run writes none either,
until a plain `qory harness compose` writes them. So after `qory run` stops at a path in the
way (exit 4) and you run the compose it prints, the next run goes through. Without the
links, some programs lose part of the harness, since they read that part from the checkout
alone:

| Runtime    | What does not reach a walled session                                       |
| ---------- | -------------------------------------------------------------------------- |
| `gemini`   | the skills, the agents, the commands, the instructions, the `files` entries |
| `amp`      | the skills, the instructions, the `files` entries                          |
| `opencode` | the instructions                                                           |
| `cursor`   | the instructions, the `files` entries                                      |
| `copilot`  | the hooks, the instructions, the `files` entries                           |

A walled run with no run key on one of these runtimes prints one line on stderr before the agent
starts, with what the compose wrote of that list, and nothing when it wrote none of it:

```text
qory run: run with --wall none for gemini's skills, agents, commands, instructions and files: a walled run has the harness in a home outside the checkout, and gemini reads those from the checkout.
```

A run with `--home`, `harness.home` or `harness.links: none` has no links with `--wall none`
either, so its line starts with what to remove:

```text
qory run: remove --home, harness.home and harness.links: none, and run with --wall none for gemini's skills, agents, commands, instructions and files: a walled run has the harness in a home outside the checkout, and gemini reads those from the checkout.
```

With no `--home`, `harness.home` or `harness.links` set, after a compose at `.qory/harness`
that wrote no links, the line starts with the compose that writes them:

```text
qory run: run qory harness compose, then run with --wall none for gemini's skills, agents, commands, instructions and files: a walled run has the harness in a home outside the checkout, and gemini reads those from the checkout.
```

A run with a run key prints no such line. `codex` gets all of it from the home, which is its
`CODEX_HOME`. `claude` gets the skills, agents, commands, output styles, hooks, MCP servers and
instructions from the home. A `files` entry `claude/<path>` does not reach a walled session on
`claude`, and no line prints: the home has it at `claude/<path>`, a session reads it through the
link `.claude/<path>`, and the launch has `--setting-sources user`.

A walled run from a run code stops with exit 2, before the agent starts, when the agent's
container would get a harness report, `<home>-report.json`, which contains the harness's
addresses. For a mount or the home, this happens before the harness is fetched and before
the run writes its inputs, home or report. For the checkout and the working folder of a read
run, it happens once the fetched stack shows that the run reads. This applies
when `harness_hidden` is `false` too: through `qory` in your cache directory, such a run
would read the reports of the runs on this machine whose harness is hidden. The
container gets each mount of `wall.mounts` and `--mount` and the home, read-only, and a
read run also gets the checkout and the working folder. A read run with a setup gets them
from a copy: see [Read workflows](run-reviews.md#read-workflows). The run stops when a mount of
`wall.mounts` or `--mount`, or the checkout or working folder of a read run:

- is, contains or lies inside `qory` in your cache directory, where qory writes the home
  and the harness report of each run with a run key or a run code that has no `--home`
  or `harness.home`;
- is or contains the harness report of this run, beside the home that `--home` or
  `harness.home` sets.

It stops as well when the home is or contains `qory` in your cache directory. A home
that lies inside that folder, as the default under `qory/homes` does, passes, and so
does a home elsewhere: this run's report is beside the home, not inside. qory compares
each path through links, and in any letter case on a disk that ignores case, as macOS
does by default. The code is used, so qory needs a new one:

```text
remove /home/dev/.cache from --mount: it contains /home/dev/.cache/qory, where qory writes the harness report of each run with a run key or a run code that has no --home or harness.home, and the agent's container has every mount; the code is used
remove /srv/qory-homes from --mount: it contains /srv/qory-homes/app-1a2b3c4d-report.json, the harness report of this run, and the agent's container has every mount; the code is used
The checkout /home/dev contains /home/dev/.cache/qory, so the run did not start
  qory writes harness reports in /home/dev/.cache/qory; the code is used
The working folder /home/dev contains /home/dev/.cache/qory, so the run did not start
  qory writes harness reports in /home/dev/.cache/qory; the code is used
```

The other lines of this stop start:

- `remove <path> from wall.mounts in forager.yaml: …`, for a mount of `wall.mounts`,
  with the rest as for `--mount`;
- `The checkout <folder> is <cache>, so the run did not start` and `The working folder
  <folder> is <cache>, …`, for a checkout or a working folder that is `qory` in your
  cache directory, and the same with `lies inside` in place of `is`, for one that lies
  inside it, each with the detail line `qory writes harness reports in <cache>`;
- `The checkout <folder> contains <report>, so the run did not start`, and `The working
  folder <folder> contains <report>, …`, for one that contains the report, each with the
  detail line `That file is the harness report of this run, which qory writes`. Both
  texts end with `; the code is used`. A line 1 of more than 100 characters after `qory
  run: ` moves `so the run did not start` to line 2, and the detail is line 3. For
  either, this takes another path to the same folder, such as one in another letter
  case or through a bind mount: a home inside the checkout or the working folder, by its
  path or its links, stops the run earlier, with `set --home to a folder outside
  <folder>: …`;
- `set --home or harness.home to a folder that does not contain <folder>: the home
  <home> is mounted read-only into the agent's container, and qory writes the harness
  report of each run with a run key or a run code that has no --home or harness.home
  under <folder>; the code is used`, and `set --home or harness.home to a folder other
  than <folder>: …` for a home that is the folder.

The working folder lies outside the checkout when `--home` names a composed home whose
report lists another checkout.

Given a run key, `qory run` composes under four rules, so that a branch of the checkout
does not pull files of this machine into the harness or set the machine's settings of the
compose:

- A module or a stack that a file in the checkout lists by a path is read only from inside
  the checkout, with every link resolved, the directory that `exports` sets for an export
  included. Give a module outside the checkout an https git source instead. Every file of
  such a module, its `qory-module.yaml` among them, resolves inside the checkout too. The
  checkout's document and the `qory.yaml` at the checkout's root are read only from inside
  the checkout too: a `qory.yaml` that is a link to a file outside the checkout stops the
  run.
- Every git source of the harness is fetched over https only, through the run's stack
  proxy on the run's gateway, which passes only the hosts of the two lists in [Hosts of
  the stack proxy](run-settings.md#hosts-of-the-stack-proxy) and sets only the run configuration's
  harness credentials, never a credential of the run's work. The fetch reads
  none of this machine's git configuration or credentials, and the fetched sources go
  into the run's directory, which no other run reads. A local path, a `file://`,
  `ssh://` or `git://` URL, and the scp form `host:path` stop the run before git runs,
  exit 2. A URL with a user part or an `@` between `://` and the first `/` after it, a
  host with a character outside ASCII, or a URL that qory cannot read stops it too, exit
  2, before the source is fetched.
- `qory run` reads no `git` or `env` key of the checkout's `qory.yaml`, and no machine
  harness setting, such as `model` or `launch`, as under `extends`.
- The harness report of an earlier compose, such as `.qory/harness-report.json`, is not
  read: the compose pins no git source to a commit that the report lists, removes no link
  that it lists, and adds none of its replaced paths to the new report.

When a run has repositories, `qory run` fetches them on this machine once the run is open,
before the compose: the run's repository into the working folder, which is an empty folder
or an empty git working tree, and each further one under `.qory/repositories`. A run from a
run code takes them from its documents: the repository of `target`, then the repository of
each entry of `read_targets`, see [What the run takes from the
response](run-code.md#what-the-run-takes-from-the-response). Any other run takes them from
`QORY_RUN_REPOSITORIES` of the run configuration.

The repositories' host has the rules of its entry in [qory's forge
list](../contracts/harness/v1/README.md#the-forges). In a run from a run code, a host that
the list does not have takes its entry from `run_settings.forges` of the documents, the
forges that the instance admin added in Qory Apiary. For a host that the list has, its
entry wins. Each repository path matches the entry's `path_rule`, a regular expression
(RE2) matched against the whole path. With `case_fold`, two paths that differ only in
letter case are one repository. With `same_owner_reads`, each repository has the owner
of the first. On github.com, a path is owner/name, in any letter case, and of the first
repository's owner. A host with no entry has none of these rules.

Each fetch is at depth one (a work branch's history back to its base, and a step manifest
with a `put_back.base`, add history, see [The steps before the
session](run-checks.md#the-steps-before-the-session)), over https only, through the run's host
proxy on the run's gateway, which adds the credential the run configuration has for the
host, with git's hooks off and no credential helper, so no token is on this machine. qory
closes the host proxy once the repositories are fetched. The compose then fetches the harness's git
sources through the run's stack proxy, which gets none of those credentials. `qory run`
prints one line for the repositories, with `and 1 further repository` when there are
two, or `and 1 read-only repository` in a run from a run code, and then one line for each
git source of the compose:

```text
qory run: fetched example-org/shop at 0d62793fbf11 in 3.2s
qory run: fetched https://github.com/example-org/harness#main at 1dfbefcbbe51 in 0.8s
qory run: composed 12 entries from 1 module for claude
```

A fetch through one of the run's proxies that fails, as when the gateway restarts, runs
again after 1, 2 and 4 seconds, then every 8 seconds, for up to 2 minutes. `qory run` prints
one line for it:

```text
qory run: a download failed; trying again for up to 2 minutes
```

A fetch does not run again when the host or the proxy returned a 4xx status other than 429,
when the repository has no such commit or branch, or when a TLS certificate does not verify.

A run from a run code whose documents set `target_version` fetches the target's
repository at that commit: see [What the run takes from the response](run-code.md#what-the-run-takes-from-the-response).
A run on a work branch that starts on another commit of the branch shows that commit, then
the target version as its base:

```text
qory run: fetched example-org/shop at 7aa0a0103d7f, base 0d62793fbf11, in 3.2s
```

A fetch that fails stops the run before the agent starts, and the run's record shows it
as failed. For a repository of the run, the end code is `no_session`, and the line starts
with the fix: add a credential for a repository the host does not let the run read, or
check that the run's policy allows a host the gateway does not reach. For a git source of
the harness, the line is the cause, and the end code is `harness_invalid` when the host or
the run's stack proxy returned an error that a new try does not change, except a 407. qory
exits 2 for a ref that the remote does not have and for a git source that is not https, and 1
for any other failed fetch:

- `The fetch of <url> at <ref> through the run's stack proxy failed: <cause>`, `<url> has no
  branch or tag <ref>` or `<url> is not an https URL; qory fetches git sources only over
  https`, for a git source of the harness
- `The run's stack proxy, through which qory fetches the run's harness, did not open:
  <error>`, exit 1

A run that you start on a machine with `gateway.server.via` prints the fix too, such as
`check that <url> has the branch, tag or commit <ref> and that …` or `run again: the run's
stack proxy, through which qory fetches the run's harness, did not open: <error>`.

A run from a run code has used its one-use code by the time it fetches. In such a run, the
line of a failed fetch of the run's repositories has the cause alone, `The fetch of <path>
from <system> through the run's gateway failed: <git's line>`, and ends with `; the code
is used`.

A starter gives the run an empty folder or an empty git working tree that git init made.
In an empty folder, qory runs `git init` with no template. The run stops with exit 1 before
git fetches anything if the working folder:

- has any entry and no `.git`, such as a file or only `.qory`;
- is a link to an empty folder;
- is empty and, on the same file system, inside a git repository or below a `.git` on which
  git fails, such as a `.git` file that leads nowhere or a bad config;
- has a `.git` and anything else but `.qory`, with or without a commit;
- has a `.git` that is a file or a link, or that has no `HEAD`, `objects` or `refs`;
- is not the top of its git working tree;
- has a repository with a commit or a remote.

Before the fetch, qory also checks the working folder's `.git`. The run stops in the same way
if:

- its configuration has a key git init does not write, such as a filter,
  `remote.origin.proxy` or `http.sslVerify`;
- `.git` has a link anywhere under it, such as a linked `objects` folder, or
  `objects/info/alternates` or `objects/info/http-alternates`;
- `.git` has a `commondir` file or `info/grafts`;
- `.git/config` or `.git/config.worktree` is not a regular file;
- a file under `.git`, outside `.git/objects`, or under `.qory` has a second name, a hard
  link, so that a write to it in place would reach the file of the other name. git writes
  each object to a new file, so the hard links of `git clone --local` in `.git/objects`
  do not stop the run.

Start the run in a new empty folder or a new empty git working tree. In a run from a run
code, the lines for the git configuration, for the files under `.git`, and for a hard link
under `.qory` have the cause alone, such as `The working folder has the hard link <path>,
and a write to that link would change another file`, and end with `; the code is used`.

A source that breaks a rule stops the run with exit 2 before the agent starts. A stack
given to `-f` from outside the checkout is not a file in the checkout: its paths resolve
as they do on `qory harness compose`, and its git sources are fetched through the run's
stack proxy, as every git source of the harness is.

`-f` takes a stack by reference too, `<https URL>#<ref>:<folder>`, as on `qory harness
compose`. Given a run key, the run fetches the folder through the run's stack proxy,
with a `qory run: fetched` line, and every git source of the fetched stack the same way.
Its modules listed by a path are read from the fetched tree at the same commit. A
reference whose URL has a user part or an `@` between `://` and the first `/` after it
stops the run with exit 2 before anything is fetched: `Remove the user name and password
from the URL in -f.`, with the line `The run's stack proxy sets the harness credentials of
the run configuration, so a source's URL needs none.` after it. One whose host has a
character outside ASCII stops it the same way: `Write the host of the URL in -f in
ASCII.`, with two lines after it. This run
composes the hello example at a commit of the qory repository:

```sh
qory run claude -f https://github.com/qoryai/qory#<commit>:examples/hello --wall docker -- -p "/hello"
```

The runtime is the one in the stack's target. A first argument selects another, and the
run composes for it instead; name one when the target has several. Arguments after `--`
go to the runtime, after the launch template's arguments.

The report fixes no variable and adds no mount. Behind a wall, `harness.home` comes from
the `qory.yaml` in qory's configuration directory alone: another `qory.yaml` that moves
the home refuses a walled run.
A walled run from a run code with push checks, whose home `--home` or `harness.home` sets
outside `qory` in your cache directory, stops at the compose, before the home is written,
with exit 2, when its `wall.mounts` or `--mount` has a read-write mount at or inside the
home: `The mount <path> is writable and lies in the harness home, so the agent could change
the push checks; the code is used`. Any
other walled run stops on such a mount before the run opens: a run from a run code whose
home is under `qory` in your cache directory with `remove <path> from --mount: …`, see
[What `qory run` does](#what-qory-run-does), and a run with no run code, unless the mount
is the checkout's, with `make the mount <path> read-only, …`, see [A run that may write
works in a copy](run-push.md#a-run-that-may-write-works-in-a-copy). A walled run whose home has a
`push-checks.json` that qory cannot read stops before the setup and the agent, with exit
2: `Compose the harness again, and run again.`, and on the next line `The push checks in
<path> could not be read: <cause>.` It stops there with exit 2 too when the push checks
would run on another engine than the run's containers, `Switch the engine back to the
one the run started on, and run again.`, and on the next line `The push checks would run
on the engine <id>, and the run's containers are on the engine <id>.`, and when the run
API of a run from Qory Apiary fails, `Open the run through a gateway that sends the
run API address, and run again.`, and on the next line `The push checks read the
artifacts through the run API, which failed: <cause>.`, or when the run API address is
not an http or https URL: `Update the run's gateway, and run again.`, and on the next line
`The run API address that the gateway sent is not one the push checks can use: <cause>.`
The push checks run in a container of the wall's default image, `--image` or `wall.image`,
and not of the image that the run's policy selects, so a change to the repository's
`.devcontainer/` cannot turn them off. A run on a person's machine, with no run code, and
with neither `--image` nor `wall.image`, whose policy selects the image, runs them in the
run's image. The container runs under the `runtime` of the `wall.images` entry that the run's policy
selects, such as `runsc`, when that entry has one, so a check never runs under a weaker
runtime than the run's container. Otherwise it runs under the `runtime` of the default
image's entry, or the engine's default for an entry with none and for a default that is a
reference. A run from a run code with neither stops there with exit 2: `This run has no
default image for the push checks.`, and on the next line `Push checks run in the wall's
default image; the code is used`. The run stops there with exit 2 too when the engine does
not have the wall's default image: `Pull the wall's default image onto this machine, and
run again.`, and on the next line `Push checks run in it, and the engine does not have the
image <image>.` The run stops there with exit 2 when the engine's `docker info` does not
list the runtime that the checks' container runs under, such as `runsc`: `Install the
container runtime on the engine, and run again.`, and on the next line `The push checks'
container runs under the runtime <runtime>, and the engine does not have it.` An engine
whose `docker info` fails, or does not list runtimes as Docker does, lets the run go on,
and so does a runtime name that Docker starts as a containerd shim although its list omits
it: a name with a `.`, a part before the first `.`, and no `/`, such as
`io.containerd.runsc.v1`. A runtime name with a `/` stops the run there with exit 2 when
the engine's list omits it: `Fix the runtime name in wall.images, and run again.`, and on
the next line `The push checks' container runs under the runtime <runtime>, and Docker
accepts no runtime name with a "/".` It stops there with exit 2 before any command of the
engine gets the image when the image is not a reference, such as a value that starts with
`-`: `Set wall.image or --image to an image reference, and run again.`, and on the next
line `Push checks cannot start from <value>. A reference starts with a letter or a digit
and has only letters, digits, and . _ / : @ -.` When Forager cannot turn on the check of
the POSTs from behind the wall, the run stops there with exit 1: `Run again.`, and on the
next line `Turning on the push checks for the POSTs from behind the wall failed, so the
run stopped before the setup: <cause>.` A walled run from a run code whose documents set
`shared_run`, or whose workflow has `judges: false` (see [The verdict of a session that
does not judge](run-code.md#the-verdict-of-a-session-that-does-not-judge)), through a gateway that
sends the run API address, turns the check on before session 1 also when its home has no
push checks: the check passes every POST that is no verdict, except that it also stops an
`/artifacts` POST that cannot be read. It passes the other POSTs until a later session's
home has push checks (see [A run of several sessions](run-code.md#a-run-of-several-sessions)). A
walled run through a gateway that sends the run API address also turns the check on before
session 1 when a type of its composed `process.yaml` has a member with `x-qory-fill`, see
[A push that sets a member that qory fills](run-code.md#a-push-that-sets-a-member-that-qory-fills).
Any other run whose home has no push checks, and a run not from Qory Apiary, start with no
check turned on.

A run from a run code stops at the same points of the push-check load and set with the same
exit status, and its line has the cause alone:

```text
The push checks in <path> could not be read: <cause>; the code is used
The push checks and the run's containers are not on the same engine.
  The push checks would run on the engine <id>, and the run's containers are on the engine <id>; the code is used
The push checks read the artifacts through the run API, which failed: <cause>; the code is used
The push checks need the docker wall, and this run has no docker wall.
  The push checks of <home> run in containers of the docker wall alone; the code is used
The push checks cannot use the run API address that the gateway sent.
  Cause: <cause>; the code is used
qory could not make the folder of the push checks' files.
  Making <folder> failed: <cause>; the code is used
This run has no default image for the push checks.
  Push checks run in the wall's default image; the code is used
The engine does not have the wall's default image, which push checks run in.
  The image is <image>; the code is used
The engine does not have the runtime of the push checks' container.
  The runtime is <runtime>; the code is used
Docker accepts no runtime name with a "/".
  The push checks' container runs under the runtime <runtime>; the code is used
Push checks cannot start from <value>, which is not an image reference; the code is used
qory could not turn on the push checks, so the run stopped before the setup.
  Turning on the push checks for the POSTs from behind the wall failed: <cause>; the code is used
```

When the run ends, qory says how, and its exit status goes with it:

- `✓ <runtime> exited 0` or `✗ <runtime> exited <n>`: the runtime exited by itself, and
  the exit status is the runtime's.
- `✗ <runtime> ended on the signal <signal>`, such as `SIGKILL` from elsewhere: exit 1.
- `✗ the run stopped: usage limit`, after the runtime's line: the gateway stopped the
  session at the limit of a model key of the run, exit 1. qory closes the run `paused`
  with the reason `model_key_limit` and the runtime's exit status, and Qory Apiary can
  continue the run. When no model key is usable and one key is at its limit, qory
  prints this line, also while another key waits for its renewal. A walled Codex run that
  gets its run configuration from Qory Apiary can start a new session instead, see [A
  Codex session that stops for its model key](run-code.md#a-codex-session-that-stops-for-its-model-key).
- `✗ the run stopped: access refused`, after the runtime's line: the gateway stopped the
  session because the model provider rejected a model key of the run, and either a model
  key of the run is usable, or no model key is usable, none is at its limit and a
  rejected key waits for its renewal, exit 1. qory closes the run `paused` with the
  reason `model_key_switch` and the runtime's exit status, and Qory Apiary can continue
  the run on a usable key, or once the key is renewed. A walled Codex run that gets its run
  configuration from Qory Apiary can start a new session instead, see [A Codex session that
  stops for its model key](run-code.md#a-codex-session-that-stops-for-its-model-key).
- `✗ the run failed: the model provider rejected every model key`, after the runtime's
  line: the gateway stopped the session because the model provider rejected every model
  key of the run, exit 1. qory closes the run `failed` with the reason
  `model_key_unauthorized` and the runtime's exit status.
- `✗ the run was cancelled: qory run got SIGTERM, and <runtime> was stopped`, or
  `SIGINT`, when the signal came while the runtime ran: exit 1. A signal that comes after
  the runtime exited changes neither its line nor the exit status.
- `✗ the run was cancelled: it reached the time limit of <d>, and <runtime> was
  stopped`: exit 124 (see [Time limits](run-settings.md#time-limits)).
- `✗ the run was cancelled: qory run got SIGTERM before <runtime> started`, or
  `SIGINT`, when the signal came before the runtime started, such as during the compose:
  exit 1. The line contains `the agent` in place of `<runtime>` when qory had not read the
  runtime yet: when the signal came late in the run's open or during the fetch of the
  run's repositories, and when the compose failed after the signal.
- `✗ <fix>`, then `the run was cancelled during <step>:` and `the steps before <runtime>
  starts may take at most 30 minutes`: the steps before the agent's start ran past their
  limit of 30 minutes (see [Time limits](run-settings.md#time-limits)), exit 124. `<step>` is the step
  that was running, and line 1 is what to do about it:

  | `<step>` | Line 1 |
  |---|---|
  | the read of the work item | `check this machine's connection to the gateway, then start the run again` |
  | the fetch of the run's repositories | `check the gateway's connection to the repositories' host, then start the run again` |
  | the compose of the harness | `check the connection to the harness's git hosts, or use fewer or smaller modules` |
  | the install of the runtime | `set pool.registry in forager.yaml to a runtime cache, then start the run again` |
  | the load of the push checks | `check that this machine's container engine responds, then start the run again` |
  | the switch to the work item's branch | `check the disk that holds the checkout, then start the run again` |
  | the copy of the checkout | `make the checkout smaller, with less history, Git LFS content and .qory/artifacts` |
  | the write of the Codex home | `check your cache directory's disk, or use fewer or smaller Codex skills, rules and agents` |
  | the fetch of the run's image | `pull the run's image on this machine before the run, or start fewer runs at once` |
  | the hooks at session 1's start | `give the hooks at the start of session 1 shorter limits, then start the run again` |
  | the setup commands | `move slow work of the lifecycle commands in devcontainer.json into the run's image` |
  | the removal of the setup container | `check that this machine's container engine responds, then start the run again` |
  | the record of what the setup changed | `make the setup commands change fewer files in the checkout, then start the run again` |
  | the copy of the commits for the steps | `check the gateway's connection to the repositories' host, then start the run again` |

  The line contains `the agent` in place of `<runtime>` when the limit came during the
  read of the work item's branch or the fetch of the run's repositories, and when the
  compose failed after the limit. A run from
  Qory Apiary prints the cause alone, from `the run was cancelled`, and a run from a
  run code ends it with `; the code is used`.
- `✗ the run failed: its events could not be recorded, and <runtime> was stopped`: the
  gateway could not take an event the session sent, exit 1.
- `✗ the run was lost: it lost contact with the gateway for 1m30s, and <runtime> was
  stopped`: exit 1.
- `✗ the run failed: the gateway stopped during the run, and <runtime> was stopped`:
  exit 1.

When the gateway closed the run and stopped the runtime, `✗ the run stopped: usage limit`
and `✗ the run stopped: access refused` come with no runtime's line before them.

When the run starts its gateway itself, the gateway may record the run's end after the runtime
exited by itself. A second line then follows the runtime's, such as `✗ the run was lost:
it lost contact with the gateway for 1m30s` or `✗ the run failed: its events could not be
recorded`, and the exit status follows it: 0 when the run completed, 1 otherwise. An end
that agrees with the runtime's exit adds no line.

Through a separate gateway, the run's starter ends the run with `qory run end`: see
[How a run ends there](run-gateway.md#how-a-run-ends-there).

### At a terminal, or on pipes

At a terminal, the session runs on a pseudo-terminal. The runtime's interface works,
and its bytes are captured as well.

The session runs on pipes instead, and `qory` reads the runtime's structured output, when:

- `--headless` is given,
- there is no terminal, or
- an argument the runtime's descriptor lists as headless is given, such as `-p` for
  Claude Code. With it the runtime has no interface anyway, so
  `qory run claude -- -p '…'` needs no flag.

## Try it: the hello example

This walkthrough uses the hello example from the [README](../README.md#try-it). Run it in
that directory. It goes in two steps: observed, then behind a wall with the model's token
kept outside.

### Observed

```sh
qory run -- -p "/hello"         # one headless turn, observed
```

The last line names the run's record: `events.jsonl` in that folder says what the agent
reached, what it printed and how it ended.

On a machine that holds an access key, a run without a wall is refused, `key_needs_wall`:
go on to [Behind a wall](#behind-a-wall). See [An access key needs a
wall](run-server.md#an-access-key-needs-a-wall).

### Behind a wall

Without a wall, the proxy sees only programs that honour it. A **wall** starts the agent
in a container. The container's one route out is the proxy.

A wall needs the `docker` command. It also needs an image for the agent to run in. Qory
publishes none: build Qory's from a checkout of `qory` at the commit `qory version`
prints. See [Qory's images](#qorys-images).

```sh
git clone https://github.com/qoryai/qory
git -C qory checkout <commit>            # the commit qory version prints
docker build -t qory-agent qory/images/agent
```

On a Mac, first set `wall.helper` to the Linux build of the same `qory` release. See
[The wall](#the-wall).

A walled run of Claude Code can keep its model key outside the container. Define the
wall, the model key and what the agent may reach in `~/.config/qory/forager.yaml`:

```yaml
apiVersion: qory.dev/v1alpha1
gateway:
  egress:
    mode: enforce
    allow: [api.anthropic.com, registry.npmjs.org]
  credentials:
    model:
      env: CLAUDE_CODE_OAUTH_TOKEN
      format: anthropic-messages
      endpoint: https://api.anthropic.com
      auth: {scheme: bearer, oauth: true}
wall:
  adapter: docker
  image: qory-agent
```

`registry.npmjs.org` is where `qory run` downloads Claude Code from.

Then pass the run a policy that selects the model key. Keep the policy outside the
checkout:

```yaml
# ~/hello-policy.yaml
version: 1
egress:
  mode: enforce
  allow: [api.anthropic.com, registry.npmjs.org]
credentials:
  - name: model
```

```sh
export CLAUDE_CODE_OAUTH_TOKEN=...       # from `claude setup-token`
qory run --policy ~/hello-policy.yaml -- -p "/hello"
```

The agent greets you as before. What changed:

- Inside the container, `CLAUDE_CODE_OAUTH_TOKEN` is a placeholder, and
  `ANTHROPIC_BASE_URL` is `https://api.anthropic.com`.
- The proxy sets the real token on each request to `api.anthropic.com`.
- The record lists those requests with the credential's name, `model`, as `credential`
  in `dev.qory.run.egress`. It never lists the token's value.
- Everything else the agent tries to reach is denied and recorded.
- The harness is in `~/.cache/qory/homes/runs/<name>-<hash>/<run id>` on Linux, or
  `~/Library/Caches/qory/homes/runs/<name>-<hash>/<run id>` on macOS, and the container has that folder
  read-only. `qory` removes that folder when the run ends. Your checkout gets no `.qory/harness`.

If you run it without a wall, the agent can read the token too. qory and the agent run as
the same user. On macOS, the agent can read the environment qory started with, where
`CLAUDE_CODE_OAUTH_TOKEN` is set. On Linux, it can read the environment that the program
that started qory, such as your shell, started with, which may contain the token. The
agent can also read the environment of any other process of yours that started with the
token set. To keep the token out of the agent's reach without a wall, run the gateway on
another machine, as in [Through a separate gateway](run-gateway.md#through-a-separate-gateway).

### When to run without a wall

If you start the agent yourself on your machine, a run without a wall is fine. There, an
agent you start without qory can reach your credentials too.

If nobody watches the run, such as a run that a work item or a schedule starts, run it
with a wall. With a run code, qory needs a wall, or the run stops before the agent starts,
with `read_needs_wall` or `write_needs_wall` (see [Read
workflows](run-reviews.md#read-workflows)). Text the agent reads, such as an issue, a web page or a
file, can contain instructions that make the agent act against you (prompt injection).
Without a wall, such an agent can read every credential stored on this machine, and a
program that ignores the proxy reaches any host. To run with a wall, see [Behind a
wall](#behind-a-wall) and [The wall](#the-wall).

## The wall

The proxy sees only programs that honour it. A **wall** makes the rest fail.

Turn it on with a `wall` section, or with `--wall docker --image <image>` for one run.
`--wall none` runs one run without the section's wall; on a machine that holds an access
key, such a run is refused (see [An access key needs a wall](run-server.md#an-access-key-needs-a-wall)).
Run without a wall, by `--wall none` or with no `wall` section in `forager.yaml`, only for
an agent you start yourself on your machine: see [When to run without a
wall](#when-to-run-without-a-wall).

With a wall:

- The runtime starts in a container, on a network with no route out.
- It reaches the proxy, and nothing else, through a relay.
- The container sees a copy of the checkout, or the checkout read-only for a read run,
  and the composed home, and the run's record directory, read-only. A run of Claude Code
  also sees a folder that holds the names of the variables its agent keeps, read-only. It
  sees nothing else of your machine.
- The composed home contains copies of the module files that the stack selects, in place
  of links: a module's folder outside the checkout is not mounted in the container.
- Of your environment, the container gets the ones `wall.env` or `--env` lists with a name
  that starts with `AGENT_`, each with the prefix removed once, and nothing else. The
  others reach only the setup container. The harness's launch variables, fixed and
  defaults, reach the agent in the container as they do outside it. See [The agent's
  variables and the setup's](run-settings.md#the-agents-variables-and-the-setups).
- Forager, the policy, the record, the access key's secret and the run key stay outside.

Behind a wall, qory must run as an ordinary user whose uid is the wall user's uid. Run
qory as a dedicated user, and set `wall.user` in forager.yaml to its uid:gid or leave it
empty. `wall.user` is numeric, `<uid>` or `<uid>:<gid>`: a name, or any other value, stops
the run. A walled run that this rule stops closes `failed` with `machine_setup_invalid` before
any container starts. With `<uid>:<gid>`, an image whose `/etc/passwd` has no line for that
uid needs none: the agent's container, the setup container and the step containers find
the user and its group under the name `qory`, so `whoami`, `git` and `ssh` work.

A wall needs the `docker` command, and an engine behind it. It also needs an image for
the agent to run in: Qory's, or yours FROM it. See [Qory's images](#qorys-images).
`wall.images` defines several, and a run's policy selects one: see [The agent's
images](#the-agents-images).

What to know:

- **The model key.** `wall.env` and `--env` do not pass it to the agent: Forager's deny
  list leaves out the value of its variable, and qory refuses the variable after `AGENT_`.
  With a run key, a run that passes it does not start: see [What is
  refused](run-gateway.md#what-is-refused).
  A model key in `forager.yaml` keeps it outside: see [The model key](#the-model-key). A
  run that then passes a value for its variable does not start: `variable_reserved` when
  the key's `env` reads that variable, and `placeholder_conflict` otherwise.
  A subscription login kept in a Mac's Keychain does not reach a container. Use an API
  key, or a token from `claude setup-token`.
- **The helper on a Mac.** Inside the container, the relay, the hook forwarder and what
  starts nested Docker are `qory`'s Linux build, mounted read-only. On Linux, that is the binary you run. On a Mac, download the
  Linux archive of the same release, for your engine's architecture. Set `wall.helper` to
  that binary.
- **What the container sees.** The checkout it was started in, or its copy, the run's
  record directory, read-only, and for a run of Claude Code, the folder of the names of the
  variables its agent keeps, read-only; no other directory. A walled Codex run also sees
  its Codex home: see [Codex behind a wall](run-runtimes.md#codex-behind-a-wall). `--mount <path>[:ro]` or `wall.mounts` shows it another one, at the same path as on your machine, such as a
  sibling checkout the session reads. A socket is never mounted. A read-write mount stops
  a run that works in a copy: see [A run that may write works in a
  copy](run-push.md#a-run-that-may-write-works-in-a-copy). A read-write mount that
  is or contains your home folder or qory's state directory stops any run first, as [The
  record](run-record.md#the-record) describes. A mount is refused before the agent starts,
  `mount_contains_forager_files`, when it is, contains or lies inside one of these:
  - this machine's qory configuration directory, which holds `forager.yaml`, the access
    key and the user `qory.yaml`;
  - a file qory reads from that directory and a link takes elsewhere: where the last
    link leads, and, for a mount that is or contains it, every link on the way;
  - qory's state directory, which holds the run records, and, for a mount that is or
    contains it, every link on the way to it;
  - the file of a `<name>_file` setting of an integration the run describes, where its
    path leads, and, for a mount that is or contains it, every link on the way to it;
  - a CI job's step file, which a CI step writes to pass values to the job's next steps
    or to its summary. A step file is the regular file that `GITHUB_ENV`, `GITHUB_PATH`,
    `GITHUB_OUTPUT`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY` or a variable of
    `wall.step_file_env` points at. `qory run` protects where the file's path leads and,
    for a mount that is or contains the file, every link on the way to it.
    `wall.step_file_env` adds the variables of another CI system, such as
    `step_file_env: [CI_STEP_ENV_FILE]`, to GitHub Actions' five; it never removes one;
  - one of Forager's program and temporary files, such as a program it starts
    outside the wall.

  For a CI job's step file, the line contains the variable:

  ```
  qory run: the mount <host path> contains <file>, the file <variable> points at, which a CI step writes to pass values to the job's next steps or to its summary; the agent could change what the job's next steps or its summary receive, so the run does not start. Mount a narrower path
  ```

  For a read-only mount, it says `the agent could read the file` instead. For a link on
  the way to the file, it says `the mount <host path> leads through a link to <file>, the
  file <variable> points at, which a CI step writes to pass values to the job's next
  steps or to its summary; the agent could point the link elsewhere`; for a read-only
  mount, `the agent could read the file`.

  For a mount that is or contains the access key, `qory run` says:

  ```
  qory run: the mount <host path> contains <dir>, which holds this machine's access key; the agent could read the key, so the run does not start. Mount a narrower path
  ```

  For any other, it says:

  ```
  qory run: the mount <host path> contains <path>, which holds one of Forager's files; the agent could change it, so the run does not start. Mount a narrower path
  ```

  For a read-only mount, it says `the agent could read it` instead.

  For the state directory, it says:

  ```
  qory run: the mount <host path> contains <dir>, which holds qory's run records; the agent could change them, so the run does not start. Mount a narrower path
  ```

  For a read-only mount of the state directory, it says `the agent could read them`
  instead. A read-write mount that is or contains the state directory stops first, with
  `make the mount <path> read-only, …`, so for a read-write mount this line appears only when the
  mount lies inside the state directory.

  For a link on the way to the state directory, to a file of the configuration
  directory or to a `<name>_file` setting's file, it names the link, which leads to
  them:

  ```
  qory run: the mount <host path> contains <link>, which leads to one of Forager's files; the agent could point it elsewhere, so the run does not start. Mount a narrower path
  qory run: the mount <host path> contains <link>, which leads to qory's run records, so the run does not start. Mount a narrower path
  ```

  For a read-only mount, it leaves out `; the agent could point it elsewhere`. The second
  line appears only for a read-only mount: a read-write mount that contains a link on the
  way to the state directory stops first, with `make the mount <path> read-only, …`.

  When the path is the checkout or the working directory, it says `the workspace <path>`
  instead of `the mount <path>`.
- **Two walled runs at once.** Two walled runs can share a checkout, or a mount of the
  same path. While another walled run is going, or its containers were left behind,
  Forager refuses a place that lies inside, or is reached through, a writable place of
  that run's, and a writable place that holds one of that run's,
  `mount_shared_with_run`; a place that is the same path as one of that run's is not
  refused. The refusal names the other run: once it has ended, remove the containers
  `docker ps --all --filter label=dev.qory.run=<id>` lists, and it no longer counts. If that
  run was killed while it held the lock of its home (`--home` or `harness.home`), the next
  `qory run` of that home removes them. While both are going, each agent sees what the
  other writes there, and changes it where its place is writable: the two can clash
  on data, but neither gets a way out of its wall. A read-only mount of a path another
  run has writable is accepted too, so what it shows can change during the run.
- **Git in a worktree.** In a git worktree, the repository's data lives in the main
  checkout, outside the worktree. So git inside the container works there only with that
  directory mounted. A clone works as it is.
- **The engine proxy.** `wall.engine_proxy_file` is the absolute path of a file that
  contains the container engine's proxy setting. The machine's start unit writes it as
  one line, `{"version": 1, "address": "127.0.0.1:3129", "password": "<43 characters of
  base64url>"}`, and the machine's Docker daemon has the same proxy and password in
  `daemon.json`. With the key, the image step of a walled run pulls the image through the
  run's proxy, under the run's policy; without it, the engine pulls over the machine's
  network. `qory run` reads the file before the run opens, and stops with exit 2 unless
  the file is a regular file and not a link, belongs to the user `qory run` runs as, has
  mode `0400` or `0600`, has at most 4 KiB, and contains exactly those three members:
  `version` 1, `address` a loopback IP address and a port, and `password` 43 characters
  of base64url with no padding. No line, event or record contains the password, and
  `qory config` lists the path alone. A walled run's image step holds an exclusive lock
  of the file, so one run at a time pulls through the engine's proxy; replace the file
  only while no run is going, since a run that opened the old file does not exclude a run
  that opens the new one.

  Pull every image the machine defines on the host before a run, and before you set the
  engine's proxy: the agent's image in `wall.images`, the image that Forager's relay
  starts from, which is the machine's default image, and the image of
  `wall.prebuild_image`. With `wall.engine_proxy_file` set, a run's wall creates the
  agent's and the relay's containers with `--pull=never`, so the engine pulls only in a
  run's image step. A run whose agent or relay image the engine does not have fails with
  Forager's line `Pull the image on this machine before you set the engine proxy: the
  engine has no image <image>, and under an engine proxy the wall pulls only in a run's
  image step.`
- **Limits.** `--cpus`, `--memory`, `--pids-limit` and `--shm-size`, or the keys of those
  names under `wall`, limit what the container uses. Sizes are written the way Docker
  writes them: a number and `b`, `k`, `m` or `g`, in either case. So `14g` is 14 GB and
  `2g` is 2 GB; `14GB` or `14GiB` is refused. A headless browser wants `--shm-size 2g`:
  an engine's default `/dev/shm` is 64 MB.
- **Your machine.** Behind a wall, the proxy reaches your machine, or a private network
  address, only for a host that `gateway.egress.allow` of your `forager.yaml` lists by
  name, in either mode. Through a separate gateway, the proxy runs on the gateway's
  machine: the rule covers that machine, and the list that counts is in the gateway's
  `forager.yaml`. See [The gateway's machine and private
  addresses](gateway.md#the-gateways-machine-and-private-addresses). It never reaches a
  link-local, multicast, or cloud metadata address. For a local model endpoint or MCP
  server, list your machine's host name, and point the harness at that name. `localhost`
  inside the container is the container.
- **Hooks in a virtual machine.** With the engine in a virtual machine, as on a Mac, the
  runtime's hooks do not reach the session. So a walled run there has no hook events. The
  log, the egress record and the structured output are there. On a Linux host, the hooks
  cross.

## Credentials the agent never has

Behind a wall, a run needs no credential inside the container. `forager.yaml` defines the
credentials the machine has, under `gateway.credentials`, each by its name. A credential's token
comes from one of three places:

- a variable of `qory run`'s environment, `env`,
- a file, `file`,
- an adapter, `adapter` (see [Adapters](#adapters)).

A run's policy selects among them by name, with an argument for an adapter, such as a
repository. A policy defines no credential.

```yaml
# ~/.config/qory/forager.yaml
gateway:
  credentials:
    model:                                  # a model key from qory run's environment
      env: CLAUDE_CODE_OAUTH_TOKEN
      format: anthropic-messages
      endpoint: https://api.anthropic.com
      auth: {scheme: bearer, oauth: true}
    product:                                # a token from an adapter of yours
      adapter: [/opt/adapters/code-host, --repo, "${argument}"]
      argument: '[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+'
```

```yaml
# the run's policy, passed with --policy
version: 1
egress:
  mode: enforce
  allow: [api.anthropic.com, git.example.com, api.git.example.com]
credentials:
  - name: model
  - {name: product, argument: acme/shop}
```

How it works:

- Forager's gateway keeps each token outside the container.
- Its proxy sets the token on the requests to the hosts the token is for. A model key's
  host is its endpoint's host.
- Where a program wants a credential set, the container gets a placeholder. It never gets
  the token.
- A push credential, `purpose: push` in the run configuration, is set only by the run's push
  proxy, for qory's push step. The run's proxy never sets it, and no placeholder of it
  reaches the container.

Without a wall, the run gets the same placeholders, and the proxy sets the same tokens.
Without a wall, qory and the agent run as the same user. So the agent can read the run's
credentials: an `env` credential from the environment qory started with on macOS, or on
Linux from the starting environment of the program that started qory; a `file` credential
from its file; and an adapter's credential by running the adapter. It can also read every
other credential this machine holds, and a program that ignores the proxy reaches the
hosts without the token. If you run without a wall, run the gateway on another machine, as
in [Through a separate gateway](run-gateway.md#through-a-separate-gateway), on a machine that holds no
other credential.

### Adapters

An **adapter** is a program of yours, written for one kind of host, such as a source code
host. It runs outside the container. It prints:

- the token,
- the token's expiry,
- the hosts, the scheme and the paths the token is for.

So `qory` defines no host itself. `argument` is the pattern the policy's argument must
match whole, and the gateway puts the argument where the adapter's words say
`${argument}`. `hosts` and `paths` on an adapter's entry are the most its answer may claim.
An [integration](run-integrations.md#integrations) is an adapter that describes itself.

### The model key

A **model key** is the key of a model API. Claude Code reads it from one of three
variables, chosen by how the key is set:

| `auth`                                | Claude Code's variable                                       |
| ------------------------------------- | ------------------------------------------------------------ |
| `{scheme: header, header: x-api-key}` | `ANTHROPIC_API_KEY`                                          |
| `{scheme: bearer}`                    | `ANTHROPIC_AUTH_TOKEN`                                       |
| `{scheme: bearer, oauth: true}`       | `CLAUDE_CODE_OAUTH_TOKEN`, a token from `claude setup-token` |

`wall.env` and `--env` do not pass the variable to the agent. Forager's deny list,
`denied-variables.json`, lists it, so the run leaves its value out, and qory refuses it
after `AGENT_`, such as `AGENT_ANTHROPIC_API_KEY` (see [The agent's variables and the
setup's](run-settings.md#the-agents-variables-and-the-setups)). A run given a run key refuses the variable
under either name: it takes the credential only through the gateway its run key names. See
[What is refused](run-gateway.md#what-is-refused).

On this machine, keep the model key outside the container: define it in `forager.yaml`, and
the run's policy selects it:

```yaml
# ~/.config/qory/forager.yaml
gateway:
  credentials:
    model:
      env: CLAUDE_CODE_OAUTH_TOKEN          # read once at run start
      format: anthropic-messages            # the API the endpoint serves
      endpoint: https://api.anthropic.com
      auth: {scheme: bearer, oauth: true}   # for ANTHROPIC_API_KEY: {scheme: header, header: x-api-key}
      key_prefixes: [sk-ant-]               # optional
```

- `format` is one of `anthropic-messages`, `openai-responses`, `openai-chat` and
  `gemini`.
- `endpoint` is the base URL of the model API: `https`, a host, an optional port and path,
  and no user, query or fragment. The proxy sets the key on every path of the endpoint's
  host, and on no other host. Under `enforce`, the run's allow list must cover that host.
- `auth` is `{scheme: bearer}`, `{scheme: header, header: …}` or
  `{scheme: basic, username: …}`. Add `oauth: true` to a bearer for an OAuth token.
- `key_prefixes`, optional, are 1 to 4 prefixes, each 1 to 32 printable ASCII characters
  without a space. If the key starts with none of them, the run does not start, and the
  message does not contain the key.
- A model key has no `hosts`, `paths` or `placeholders`.

What the run gets:

- Inside the container, the variable for the key's format and `auth` holds a placeholder,
  such as `qory-model-sets-the-credential-outside-the-enclosure` for the key `model`.
  `ANTHROPIC_BASE_URL` holds the endpoint. Claude Code's other key variables are unset
  there.
- A run that passes a value for the key's variable does not start. If the run is walled
  and the variable is the one `env` reads, such as `CLAUDE_CODE_OAUTH_TOKEN` in the
  example, the code is `variable_reserved`; otherwise it is `placeholder_conflict`. So
  once a model key is kept outside, `wall.env` and `--env` no longer name its variable.
- A credential without `format` whose `placeholders` list one of Claude Code's key
  variables stops the run, `run_configuration_invalid`. Write it as a model key.

### A static key

An API that takes a static key gets a credential with `env` or `file`:

```yaml
# ~/.config/qory/forager.yaml
gateway:
  credentials:
    tracker:
      file: /home/dev/.config/qory/tracker.key   # read at each use
      hosts: [api.tracker.example.com]
      auth: {scheme: header, header: X-Api-Key}
      paths: [/v2/*]                        # optional: the requests the key is set on
      placeholders: [TRACKER_KEY]           # optional
```

- `env` names a variable of `qory run`'s environment, read once at run start. `file` is
  an absolute path, read at each use, so whatever rotates it needs to tell no one.
- `hosts` is required: the hosts the key is set on.
- `auth.scheme` is `bearer`, `basic` with `username`, or `header` with `header`, the
  header's name.
- `paths`, when set, are where on its hosts the key goes. Under `enforce` they are also
  the run's whole reach on those hosts. Without them, the key goes on every path.
- Each of `placeholders` is a variable that holds a placeholder inside the container.
- `env` and `file` take no argument; an argument is an adapter's.
- A walled run that passes into the container the variable an `env` credential reads does
  not start, `variable_reserved`.

### A package source for checks

A check that installs packages, such as Verify's, and each `install` command of a step
manifest run with no credential. To let them download from a private package source, add
`steps: read` to the source's credential:

```yaml
# ~/.config/qory/forager.yaml
gateway:
  credentials:
    packages:
      env: PACKAGES_TOKEN
      hosts: [npm.example.com]
      auth: {scheme: bearer}
      paths: [/npm/*]                       # required with steps
      steps: read
```

- Use a token that can only read packages. With `steps: read`, the gateway adds the key to
  a check's or an install's `GET` and `HEAD` requests to these hosts and paths. Leave a
  login address out of `paths`.
- For a container registry, give the credential `basic` auth on its token host, with
  `paths` that cover only the token path, such as `/token`. The token request then gets
  the credential only for pulls, such as `scope=repository:app:pull`; any other scope
  gets none.
- A check's or an install's requests to these hosts with another method, such as `POST`,
  get 403. For example, `npm audit` warns and the install goes on. A check's or an
  install's `GET` outside `paths` goes through without the key.
- The check or the install never gets the token. The agent's session uses the credential
  as without `steps`.
- Maven and Gradle read certificates from Java's certificate store, not from the run's
  certificate bundle, so a private Maven or Gradle source does not work in checks or
  installs.
- `qory run` and `qory gateway` stop, exit 2, on `steps` with a value other than `read`, on
  `steps` without `paths`, and on `steps` on a model key: `Fix the credential <name> in
  forager.yaml.`, then the fix, such as `credential <name>: add paths`, and its reason.

### Keep the gateway's memory out of swap

On Linux, `gateway.lock_memory: true` in `forager.yaml` keeps every page of the gateway's
process in RAM, so that no key the gateway holds is written to swap. A `qory run` with no
separate gateway starts the gateway in the `qory run` process, so the lock covers that whole
process. Through a separate gateway, the lock is set by that gateway's `forager.yaml`: see
[Through a separate gateway](run-gateway.md#through-a-separate-gateway). The default is `false`.

1. Set the locked-memory limit of the process to unlimited: `LimitMEMLOCK=infinity` in a
   systemd unit, `ulimit -l unlimited` in a shell, or `--ulimit memlock=-1` in Docker. Or
   give the process the capability `CAP_IPC_LOCK`, which lifts the limit.
2. Set `gateway.lock_memory: true`.

If the lock fails, the gateway does not start, and the error starts with the fix, such as
`raise RLIMIT_MEMLOCK to unlimited: LimitMEMLOCK=infinity in a systemd unit, or ulimit -l
unlimited`. On any other system, `true` stops the gateway: `set gateway.lock_memory to
false: Forager locks memory only on Linux, and this system is darwin`.

### TLS on credential hosts

For the hosts of the credentials and tools the policy selects and the hosts with path
rules, and no other, the proxy ends the container's TLS itself. It uses an authority made
for the run. The authority's key never leaves the gateway.

The container receives one bundle to trust: its image's authorities, and the run's
certificate. The bundle goes in through these variables:

- `SSL_CERT_FILE`
- `GIT_SSL_CAINFO`
- `NODE_EXTRA_CA_CERTS`
- `REQUESTS_CA_BUNDLE`
- `CURL_CA_BUNDLE`
- `AWS_CA_BUNDLE`

Or through the variables `wall.ca_env` lists, in place of these.

The certificate also goes into the files of the image that hold its authorities, such as
`/etc/ssl/certs/ca-certificates.crt`, for a program that reads a fixed file. If a program
of your image reads another file or variable, add it to `wall.ca_trust`:

```yaml
wall:
  ca_trust:
    - {encoding: pem, path: /opt/tool/certs.pem}   # a file of the image
    - {encoding: pem, variable: TOOL_CA_FILE}      # a variable that names a file
```

`wall.ca_trust` adds to the variables and files, and `wall.ca_env` replaces the six
variables. An entry has a `path` or a `variable`, and `pem` is the only `encoding`. A file
that the image does not have, or that the container's user can write, stays as it is.

If your image needs a private authority, add it to the image's system store, such as
`/etc/ssl/certs/ca-certificates.crt`: the bundle's authorities come from there. A run with
no credential and no path rules has no bundle, and each program reads its default file. So
add the authority to that file too when it is another one, such as `certifi`'s for
Python's `requests`. `wall.ca_trust` adds the run's certificate, not an authority of the
image.

A run without a wall gets the same variables, `wall.ca_env` included, and none of
`wall.ca_trust`. They point at
`ca-bundle.pem` in the run's directory: this machine's authorities and the run's
certificate. Forager reads the authorities from the first of
`/etc/ssl/certs/ca-certificates.crt`, `/etc/pki/tls/certs/ca-bundle.crt`,
`/etc/ssl/ca-bundle.pem` and `/etc/ssl/cert.pem` that this machine has. With none of them,
the run stops.

The record lists the terminated hosts. For each request to one, it lists the method, the
path and `credential`, the name of the credential whose token it carried.

Every other host stays a tunnel that nobody reads.

## Qory's images

`qory`'s repository defines two images for the agent under `images/`, and one a run
builds its target's image in, for `linux/amd64` and `linux/arm64`. A fourth, for a machine
that runs one run, is built from them: see [The machine image](#the-machine-image). They
are not published for you to pull: you build them, by hand as below, and a workflow of the
repository builds and checks them on a change. Build them from a checkout of `qory` at the
commit `qory version` prints, since each commit pins the versions of the images' tools:

```sh
git clone https://github.com/qoryai/qory && cd qory
git checkout <commit>                    # the commit qory version prints
docker build -t qory-agent images/agent
docker build -t qory-agent-docker --build-arg BASE=qory-agent images/agent-docker
docker build -t qory-prebuild --build-arg BASE=qory-agent-docker images/prebuild
```

| Image | What it holds |
|---|---|
| `agent` | `git`, `gh`, Node, the system's authorities, Chromium, and the tools under **Tools** below |
| `agent-docker` | `agent`, and Docker's daemon, command and Compose plugin |
| `prebuild` | `agent-docker`, the `devcontainer` command `@devcontainers/cli` 0.89.0, and Docker's `buildx` plugin: the image a run builds its target's image in, behind its wall |

Every version and every download's sum is a build argument, with its default in the
Dockerfile. A build checks each download against its sum. It installs Debian's packages from
the snapshot of one date, `DEBIAN_SNAPSHOT`, and upgrades those of the base image from it.

None of them contains an agent runtime, such as Claude Code or Codex. The machine installs
the runtime at run time, and Forager mounts it read-only at `/qory/runtime/<runtime>`,
with the program the launch starts in its `bin` folder, such as
`/qory/runtime/claude/bin/claude`. An image you build FROM them needs no runtime either.

What each of them does:

- **Any user.** The container runs as your user, whom the image does not know. In the
  agent's session, `HOME` is `/home/agent`, which every user may write. In a step before
  the session, `HOME` is `/home/qory-step` (see **The home folder of a step** in [The
  steps before the session](run-checks.md#the-steps-before-the-session)).
- **No setuid program.** None is needed, and none is there.
- **Nothing runs by itself.** It has no entry point. `gh`, `git` and `npm` neither check
  for updates nor ask for input, which a run under `enforce` would otherwise show as
  denied connections.
- **Docker.** `agent-docker` holds the daemon for nested Docker. The image starts
  nothing: define it in `wall.images` with `docker: true` and the `runtime` that fits your
  machine, `sysbox-runc` or `runc`, and `qory run nest` starts the daemon for a session
  whose workflow sets `docker: true`. See [Nested Docker](#nested-docker).
- **Browser.** `agent` has Chromium at `/usr/bin/chromium` and the packages Chromium
  depends on, with no recommended packages, and Noto's fonts for Latin and other
  scripts, CJK and color emoji. It has no sandbox helper, so start Chromium with
  `--no-sandbox`. On a read-only `HOME`, set `XDG_CONFIG_HOME` and `XDG_CACHE_HOME` to a
  writable folder.
- **Tools.** `agent` has `ffmpeg` and `ffprobe`, ImageMagick's `magick`, poppler's
  `pdftoppm`, `qpdf`, `rsvg-convert`, Graphviz's `dot`, Tesseract OCR's `tesseract` with
  28 languages, `pandoc`, Python 3 with PyYAML, Requests, Beautiful Soup, lxml,
  cssselect, Pillow, openpyxl and python-docx, `jq`, `yq` (the Python wrapper of `jq`
  for YAML), `curl`, ripgrep's `rg`, `sqlite3`, `zip`, `unzip`, `xz`, `file`, `tree`,
  `less`, `bc`, `envsubst`, `rsync` and `patch`, each from Debian's snapshot with no
  recommended packages. Tesseract's languages are Bulgarian, Croatian, Czech, Danish,
  Dutch, English, Estonian, Finnish, French, German, Greek, Hungarian, Irish, Italian,
  Latvian, Lithuanian, Maltese, Norwegian, Polish, Portuguese, Romanian, Russian,
  Serbian, Slovak, Slovenian, Spanish, Swedish and Ukrainian.
- **Parsers.** `agent` has the Node packages `typescript` 5.9.3, `libpg-query` 18.2.4,
  `parse5` 8.1.1, `postcss` 8.5.33, `postcss-scss` 4.0.9, `web-tree-sitter` 0.27.3 and
  `yaml` 2.9.1 in `/opt/qory/parsers`, so a script can parse code without running it. Load
  a package from there by its path, for example
  `require('/opt/qory/parsers/node_modules/parse5')`, and `web-tree-sitter` by its file,
  `require('/opt/qory/parsers/node_modules/web-tree-sitter/web-tree-sitter.cjs')`; a
  session's `inputs.json` has that `node_modules` folder as `qory.parsers_path`. The
  folder `/opt/qory/parsers/grammars` has the tree-sitter grammars of Go, Rust, Java, C#,
  Ruby, PHP, Kotlin and Swift, one `<language>.wasm` file each, which `web-tree-sitter`
  loads, `grammars.json`, which lists each grammar's file, file name extensions and
  comment node types, and `licenses/`, the licence of each grammar and of
  `web-tree-sitter`; a session's `inputs.json` has the folder as `qory.code_grammars`.
  Swift's grammar is the `.wasm` file of the tree-sitter-swift 0.7.3 release, checked
  against its sha256 sum; the others come from their npm packages. The
  folder belongs to root
  and is read-only for every other user, so a session cannot change a parser. The
  packages are installed from `images/agent/parsers/package-lock.json`, which has the
  version and the sha512 sum of each package, and none runs a script at install.
  `libpg-query` is WebAssembly, parses PostgreSQL's dialect only, and needs no network at
  run time.

To add what your agents need, build yours FROM one of them, and check it:

```dockerfile
FROM qory-agent
RUN apt-get update && apt-get install -y --no-install-recommends make \
 && rm -rf /var/lib/apt/lists/*
```

```sh
docker build -t my-agent:1 .
qory image check my-agent:1   # checks everything but a runtime, which the image does not need
```

Push it to a registry of yours and name it by digest, in `wall.image` or as a `ref` of
`wall.images`, so every run starts the same one.

`qory image check` checks an image against what the wall needs of it. With no image, it
checks `wall.image`. A name of `wall.images`, given or in `wall.image`, is read as that
image's `ref` first, as `--image` reads it. It prints a line per check, and exits 1 when
one fails.

- From outside: the engine holds the image, for the platform the engine runs; the image
  sets `HOME`; the reference is pinned by digest or not, which fails nothing. Then it
  reads every file of the image, as `docker export` writes them, and fails a file that
  is setuid or setgid or has file capabilities.
- From inside: it starts the image the way the wall starts the agent, as a user the image
  does not know, with no capability and no network. `qory`'s Linux build then checks
  that `HOME` takes a file from that user, the authorities are where the wall reads
  them, `/bin/sh` is there for the runtime's hooks and the session's API-key approval,
  `git` runs, and so does the command line of each forge `qory` works with, such as `gh`
  for GitHub. It checks that `git` is 2.32 or later, the first git that reads
  `GIT_CONFIG_GLOBAL`. It reports whether `dockerd` is in a system directory, and checks
  that what the daemon runs is there too.
- A missing `git` fails the image. A missing command line of a forge, `gh` too, is a note:
  `qory` runs none of them. The note reads `no gh on the image's PATH, /usr/bin:/bin`.

`qory image check` checks no runtime, such as Claude Code, and prints no line for one:
no image contains a runtime. The machine installs the runtime, and Forager mounts it at
`/qory/runtime/<runtime>` and checks it when a run starts.

The Linux build is the one the wall uses: `wall.helper`, for your engine's architecture,
or on Linux the `qory` you run when `wall.helper` is not set.

## The machine image

`images/machine` is the image of a machine that runs one run from a run code. It is
`agent-docker` with `qory`, a user `qory`, and an archive of the `agent-docker` and
`prebuild` images. Any host that starts containers can use it: start one container for
each run, and delete it after the run. Do not restart it, since a run code works once.

Build it after the three images of [Qory's images](#qorys-images), from the same checkout.
The archive comes from a folder outside the checkout:

```sh
mkdir ../machine-images
docker build -t qory .
docker save --output ../machine-images/images.tar qory-agent-docker qory-prebuild
docker build -t qory-machine --build-context images=../machine-images images/machine
```

The container starts as root, and needs:

- A sandbox of its own that may run a Docker daemon, such as a virtual machine or Sysbox.
  A user namespace alone shares the host's kernel, so use it only for your own work. On a
  host that it shares, never start it with `--privileged`: a run could take over the host.
- A network that reaches the gateway's address. It needs no other, so block the rest,
  above all a cloud's metadata address.
- A volume at `/var/lib/docker`, for the images and the containers, and one at
  `/var/lib/qory-machine`, for the run's working folder and the logs. The loaded images
  take about 3 GB of the first.
- More than 30 seconds between SIGTERM and SIGKILL. After SIGTERM, `qory run` pushes the
  agent's work and ends.
- These files in `/run/qory-machine-start`. They may be links, and the folder may be
  read-only. Let only root read them: `start-data` contains the run code.

| File | Contents |
|---|---|
| `start-data` | `{"version": 1, "run_code": "qecr_…", "gateway": {"url": "https://gateway.example:8443", "address": "192.0.2.7"}, "max_lifetime_minutes": 60}`. The container reaches the gateway's name at `address`. After `max_lifetime_minutes`, from 15 to 10080, the run is stopped as by SIGTERM |
| `forager.yaml` | `qory`'s machine settings, the whole file: see [forager.yaml](run-settings.md#forageryaml) |
| `gateway-ca.pem` | Optional: the certificate of the gateway or of its authority, in PEM, when no public authority signed it. It is added to the system's list |
| `run-code-lines` | Optional: the lines `registry`, `apiary` and `runtimes` of [the run code's file](run-code.md#the-run-key-from-a-run-code) |
| `daemon.json` | Optional: Docker's settings, such as `default-address-pools` and `runtimes`. `proxies` is replaced. With a `cgroup-parent`, the start sets [no memory limit](#the-machines-cpus-and-memory) |

A `forager.yaml` for this image, for a pool whose registry is `registry.example`:

```yaml
apiVersion: qory.dev/v1alpha1
wall:
  adapter: docker
  image: agent-docker
  images:
    agent-docker:
      ref: qory-agent-docker
      runtime: <runtime>
      docker: true
    prebuild:
      ref: qory-prebuild
      runtime: <runtime>
      docker: true
  images_allow:
    - prefix: registry.example/
      runtime: <runtime>
      docker: true
  prebuild_image: prebuild
  user: "1001:1001"
  engine_proxy_file: /etc/qory/engine-proxy.json
```

- `ref`: the two images have these names in the container's Docker.
- `<runtime>`: `sysbox-runc` or `runc`. [Nested Docker](#nested-docker) describes which one
  fits. The image contains `runc`, which needs no entry under `runtimes` in `daemon.json`.
  It does not contain `sysbox-runc`: add it to the container, and to `runtimes` in
  `daemon.json`.
- `images_allow`, `prebuild_image` and `user`: a run that builds its target's image stops
  without them. The user `qory` of the image has the uid and the gid 1001.
- `engine_proxy_file`: the start writes this file, with the password of Docker's proxy.

### The machine's CPUs and memory

Set the CPU and memory limits on the container. The start reads them from the container's
control group, version 2, and applies them to the agent:

- **CPUs.** The start gives the container's CPU limit to `qory run` as `--cpus`, rounded
  down to two decimals: 4 or 3.5, for example. If `forager.yaml` sets `wall.cpus`, that
  value applies instead. The agent gets no CPU limit from the start when the container has
  none, when its limit is not below the host's number of CPUs, when `docker info` reports
  no CPU quotas, or when processes are in the container's control group itself. With the
  limit, Node and Python count that many CPUs, rounded up. `nproc`, Go, Ruby and the
  containers that the agent starts still count the host's: see [CPU and memory
  limits](https://github.com/qoryai/forager/blob/main/docs/wall.md#cpu-and-memory-limits)
  for the full list.
- **Memory.** The containers of the machine's Docker, the agent's included, together get the
  container's memory limit less a reserve for `qory` and Docker. The reserve is one eighth
  of the limit, and at least 512 MiB: 1 GiB of 8 GiB. When the agent's commands use more,
  the kernel ends a process in one of these containers, and `qory run` continues. In the
  agent's container, the kernel ends a command before the agent in most cases. The start
  sets this limit on the control group `/docker` before Docker starts.

The start sets no memory limit in these cases, and a command that uses all of the memory can
then end the whole run:

- The container has no memory limit, or one under 2 GiB.
- The container cannot write to its control group.
- `daemon.json` has a `cgroup-parent`. That value stays: set a limit on that group yourself.
- Setting the limit failed. The container's log then has a line about it.

### The machine's log and exit status

The container's log has a line for each stage of the start, `qory run`'s status lines, and
a line `qory-machine-usage` with memory and disk use, at the start and when a figure
changed. `mem_available_min_mib` in it is the least memory that was available: the lower
of what the container's limit and the limit of Docker's containers leave. The agent's
output is not in the container's log: `/var/lib/qory-machine/qory-run.log` has that, and
`dockerd.log` beside it has Docker's log.

| Exit status | Meaning |
|---|---|
| that of `qory run` | `qory run` started |
| 1 | The start failed. The log ends with the fix, or with the fix and one `qory-machine-usage` line |
| 143 | The container was stopped, or its time ended, before `qory run` started |

## The agent's images

A machine that serves several kinds of work defines several images in `forager.yaml`,
each by a name. A run's policy selects one by that name. A repository never names an
image.

```yaml
# ~/.config/qory/forager.yaml
wall:
  adapter: docker
  image: go                 # the default: a name below, or a reference
  images:
    go:
      ref: ghcr.io/acme/agent-go@sha256:…
    go-docker:              # experimental: nested Docker
      ref: ghcr.io/acme/agent-go-docker@sha256:…
      runtime: sysbox-runc
      docker: true
```

```yaml
# the run's policy, from the server or passed with --policy
version: 1
egress:
  mode: enforce
  allow: [api.anthropic.com]
image: go-docker
```

- `ref` is the image. Pin it by digest to run the same image every time.
- `runtime` is the container runtime the wall starts the image under. Your engine must
  have it. Without it, the engine's default runs the image. An image with `docker: true`
  needs one: see [Nested Docker](#nested-docker). The push checks' container runs under
  the `runtime` of the entry that the run's policy selects, or of the
  `wall.images_allow` entry of a reference, when it has one, and otherwise under the
  `runtime` of the default image's entry, or the engine's default for an entry with none
  and for a default that is a reference.
- `wall.image` sets the default, and `--image` sets another for one run: a name of
  `wall.images`, or a reference. A name is read as that image first.
- A policy's selection wins over the default, `--image` included. A run whose policy
  selects no image starts in the default.
- A run whose `--policy` selects an image needs no default, unless `wall.images_allow`
  is set. A machine that reports to a server sets `wall.image`: the server's run
  configuration arrives once the run starts, and may select none. A run from a run code
  also runs its push checks in that image, and stops without it.
- `wall.images_allow` lists where a run's image may come from when the run's policy
  names it by a reference instead of a name of `wall.images`: the prefixes of the
  references the machine runs, such as `registry.example/agents/`. The reference must
  be pinned by digest, `NAME@sha256:` and 64 lower-case hexadecimal digits. The list
  needs a default, `wall.image` or `--image`, whose runtime an image under a plain prefix
  starts under. Without the list, a run whose policy names an image by reference is
  refused.
- An entry of `wall.images_allow` can also give a `runtime` and nested Docker. An image
  under it starts under that runtime, with nested Docker when `docker` is true. The
  longest entry that covers a reference decides:

  ```yaml
  wall:
    image: agent                     # a default is still required
    images_allow:
      - registry.example/tools/      # the default's runtime, no Docker
      - prefix: registry.example/org/
        runtime: sysbox-runc
        docker: true
  ```
- `qory config` lists the images, and shows whether `wall.image` is a name of
  `wall.images` or a reference. A mistyped name shows as a reference.

Before the run starts, `qory run` refuses a `--policy` that selects an image by a name
`wall.images` does not define, or by a reference not pinned by digest, or one for a run
without a wall. A `--policy` that names a reference pinned by digest goes to the run: a
reference under none of `wall.images_allow` stops the run as it starts,
`image_not_allowed`, and the run is recorded. A server's run configuration that selects
an image `wall.images` does not define, or a reference under none of the prefixes, stops
the run as it starts. Every command that
reads `forager.yaml` refuses `docker: true` without a `runtime`, and a prefix with a
`runtime` or `docker` that another entry of `wall.images_allow` also lists.

`dev.qory.session.started` names the image the session started in: `image`, the
reference. For an image of `wall.images` it also has `image_name`. It has
`container_runtime` when the image starts under a runtime, an image by reference
included, and `docker: true` when the session has a Docker daemon. `dev.qory.run.policy_applied` records `image` when
the policy selects one.

### Nested Docker

*Experimental: it may change.*

An image with `docker: true` allows nested Docker: a Docker daemon inside the wall,
separate from the machine's. A session gets one only when its workflow sets `docker: true`
in the stack and the session writes, and so does the join that builds the target's
image. Any other session gets none, a read run, a reading session, a review join and a run with no
workflow included. With the daemon, the agent's tests can start a database, and the agent can
build and run images.

A session whose workflow sets `docker: true` on an image without Docker stops before the
agent starts, exit 1:

```
Allow Docker for the image <image>, or remove docker: true from the workflow <workflow> (image_without_docker)
```

`<image>` is the image's name in `wall.images`, or its reference. A run from a run code
ends the line with `; the code is used`.

Define an image with `docker: true` only where every such session may get one: any
policy can select it.

It needs Docker Engine 28 or later; with an older engine, the run is refused before it
starts. It also needs a `runtime` on the image, and your machine decides which:

- **`sysbox-runc`**, on a Linux machine that has
  [Sysbox](https://github.com/nestybox/sysbox) registered as `sysbox-runc`. Sysbox gives
  the container a separate root, a user of your machine that is not root. A Mac's engine
  has no Sysbox: run these images on a Linux machine that has it.
- **`runc`**, only where `qory` and its Docker engine themselves run in a pod with
  `hostUsers: false`, whose root is not the host's root. Docker includes `runc`. On any
  other machine, a run whose image has `runc` and `docker: true` is refused before any
  container starts, also when none of its sessions asks for Docker.

Such a pod also needs `binfmt_misc` blocked on its node, and DNS settings when a network
policy blocks the cluster's DNS. Forager's [Docker under runc in a
pod](https://github.com/qoryai/forager/blob/main/docs/wall.md#docker-under-runc-in-a-pod)
has the steps.

Use `runc` for your own work only. Whoever writes the image, its base image or the dev
container features in it is root in the agent's container and the app's, and can take the
run's key with no fault needed. The agent and the app that a run starts are not root there:
they need a security fault first. The limit holds for a run that builds its target's image
too: the steps of that build are root only inside their containers, and need a security
fault first.

Under `runc`, the app that a run starts has the limits of the agent's Docker: no added
rights, no network of the machine, and no bind outside its working folder. When the app
does not start after a refusal, its stop line says what it asked for.

What the image holds:

- `dockerd`, and what it starts, `containerd`, `runc` and `iptables` among them, in
  `/usr/local/sbin`, `/usr/local/bin`, `/usr/sbin`, `/usr/bin`, `/sbin` or `/bin`. These
  directories are the daemon's whole `PATH`; the run's `PATH` is never searched.
  [Qory's](#qorys-images) `agent-docker` has them there, as does
  `docker:dind`. `qory image check` says whether an image does.
- The agent's user and group, in its `/etc/passwd` and `/etc/group`, when `wall.user` is a
  uid with no gid.

How it works:

- The wall starts the session's container as its root, and `qory`'s helper runs there as
  that root. It starts `dockerd` on a socket only that root reaches, and a filter on
  `/var/run/docker.sock`. Then it runs the agent as its user, with no capabilities.
- Under `sysbox-runc`, a session without a daemon also starts as the container's root:
  the helper runs `nest --no-daemon`, drops every capability and becomes the agent's user.
- The daemon gets none of the run's environment but the proxy and, when the run has
  one, its certificate bundle. The agent gets the run's environment.
- The daemon and the agent's docker configuration get the proxy with no user name or
  password. A container the agent starts and a `docker build` get the proxy from them, so
  they do not get the session's proxy password and cannot write it into an image.
- The helper writes the agent's docker configuration, which gives the containers the
  agent starts the proxy, to `/run/qory/docker`: the agent's alone, mode `0700`, in a
  `/run/qory` that is root's, mode `0755`, so the agent's `docker` command reads it. A
  `/run/qory` already in the image is set to that owner and mode, and a link at either
  path stops the run. A `DOCKER_CONFIG` the run sets, and not empty, takes the place of
  this configuration, and must then set the proxy itself.
- The agent reaches the daemon only through the filter. The filter refuses what could
  change the wall's read-only places, with one line the `docker` command prints, such as
  `qory: --privileged is not allowed in this session`. It refuses, for example, a
  privileged container, the host's namespaces, added capabilities, devices, security
  options other than `no-new-privileges`, a runtime other than `runc`, a bind outside the
  working folder or read-write over a read-only path, a network driver other than
  `bridge`, and `docker build --network=host`.
- Files a container writes to its binds go back to the agent's user when the container
  ends, so the agent can change and delete them. When the session ends, the containers
  still running are stopped.
- The daemon does not read the image's `/etc/docker/daemon.json`.
- The containers the agent starts are inside the wall. They reach the proxy and nothing
  else. What they reach is decided and recorded like the agent's traffic, apart from the
  run API and the route to qory: through the proxy that the docker configuration gives
  them, their requests to the run API get 403 `run_api_no_session`, and the proxy denies
  `host.qory.invalid` to them.
- The daemon pulls through the proxy, so allow the registries it pulls from. For Docker
  Hub: `registry-1.docker.io`, `auth.docker.io`, and the hosts it sends the layers from,
  such as `production.cloudfront.docker.com`. The record lists the ones it was denied.
- The containers the agent starts do not trust the run's authority unless the agent copies
  its bundle into them, as a bind outside the working folder is refused.
- Mount nothing your machine's root must protect: the container's root may reach the
  mounts as your machine's root.

## The other pages

- **[Settings of a run](run-settings.md)**: `forager.yaml`, the time limits, the limits
  of each run, the stack proxy's hosts, and variables.\
  <a id="forageryaml"></a>[forager.yaml](run-settings.md#forageryaml) ·
  <a id="key-shapes-and-credential-names"></a>[Key shapes and credential names](run-settings.md#key-shapes-and-credential-names) ·
  <a id="time-limits"></a>[Time limits](run-settings.md#time-limits) ·
  <a id="the-inactivity-limit"></a>[The inactivity limit](run-settings.md#the-inactivity-limit) ·
  <a id="how-the-runtime-is-stopped"></a>[How the runtime is stopped](run-settings.md#how-the-runtime-is-stopped) ·
  <a id="limits-of-each-run"></a>[Limits of each run](run-settings.md#limits-of-each-run) ·
  <a id="hosts-a-module-declares"></a>[Hosts a module declares](run-settings.md#hosts-a-module-declares) ·
  <a id="hosts-of-the-stack-proxy"></a>[Hosts of the stack proxy](run-settings.md#hosts-of-the-stack-proxy) ·
  <a id="a-runs-variables"></a>[A run's variables](run-settings.md#a-runs-variables) ·
  <a id="the-agents-variables-and-the-setups"></a>[The agent's variables and the setup's](run-settings.md#the-agents-variables-and-the-setups)
- **[Claude Code, Codex and other runtimes](run-runtimes.md)**: how qory installs and
  checks the agent's program, and how it runs behind a wall.\
  <a id="runtimes"></a>[Runtimes](run-runtimes.md#runtimes) ·
  <a id="the-runtimes-program"></a>[The runtime's program](run-runtimes.md#the-runtimes-program) ·
  <a id="a-pinned-version"></a>[A pinned version](run-runtimes.md#a-pinned-version) ·
  <a id="npms-signature"></a>[npm's signature](run-runtimes.md#npms-signature) ·
  <a id="claude-code-behind-a-wall"></a>[Claude Code behind a wall](run-runtimes.md#claude-code-behind-a-wall) ·
  <a id="codex-behind-a-wall"></a>[Codex behind a wall](run-runtimes.md#codex-behind-a-wall) ·
  <a id="codex-arguments-that-stop-a-run"></a>[Codex arguments that stop a run](run-runtimes.md#codex-arguments-that-stop-a-run) ·
  <a id="a-limited-session-on-codex"></a>[A limited session on Codex](run-runtimes.md#a-limited-session-on-codex)
- **[Tools and integrations](run-integrations.md)**: the programs that serve hosts for a run, or
  give it a credential for an outside system.\
  <a id="tools-the-agent-reaches"></a>[Tools the agent reaches](run-integrations.md#tools-the-agent-reaches) ·
  <a id="integrations"></a>[Integrations](run-integrations.md#integrations) ·
  <a id="what-an-integration-describes"></a>[What an integration describes](run-integrations.md#what-an-integration-describes) ·
  <a id="the-integrations-entry"></a>[The integrations entry](run-integrations.md#the-integrations-entry) ·
  <a id="what-qory-does-with-a-declaration"></a>[What `qory` does with a declaration](run-integrations.md#what-qory-does-with-a-declaration) ·
  <a id="which-program-runs"></a>[Which program runs](run-integrations.md#which-program-runs) ·
  <a id="where-a-program-may-live"></a>[Where a program may live](run-integrations.md#where-a-program-may-live) ·
  <a id="who-may-own-and-write-it"></a>[Who may own and write it](run-integrations.md#who-may-own-and-write-it) ·
  <a id="settings-and-secrets"></a>[Settings and secrets](run-integrations.md#settings-and-secrets) ·
  <a id="a-name-gatewaycredentials-defines-too"></a>[A name `gateway.credentials` defines too](run-integrations.md#a-name-gatewaycredentials-defines-too) ·
  <a id="which-integrations-are-described"></a>[Which integrations are described](run-integrations.md#which-integrations-are-described) ·
  <a id="what-stops-a-run"></a>[What stops a run](run-integrations.md#what-stops-a-run) ·
  <a id="the-credential-role"></a>[The credential role](run-integrations.md#the-credential-role) ·
  <a id="paths"></a>[Paths](run-integrations.md#paths) ·
  <a id="see-an-integration"></a>[See an integration](run-integrations.md#see-an-integration)
- **[The record](run-record.md)**: what qory keeps of each run, how it masks secret values, and how to
  send a record again.\
  <a id="the-record"></a>[The record](run-record.md#the-record) ·
  <a id="resending-a-runs-record"></a>[Resending a run's record](run-record.md#resending-a-runs-record) ·
  <a id="secret-values-in-qorys-lines"></a>[Secret values in qory's lines](run-record.md#secret-values-in-qorys-lines)
- **[Runs and Qory Apiary](run-server.md)**: this machine's access key, and runs that another
  system starts.\
  <a id="the-server"></a>[The server](run-server.md#the-server) ·
  <a id="the-access-key-and-the-instance"></a>[The access key and the instance](run-server.md#the-access-key-and-the-instance) ·
  <a id="enrol-with-a-code"></a>[Enrol with a code](run-server.md#enrol-with-a-code) ·
  <a id="replace-the-machines-access-key"></a>[Replace the machine's access key](run-server.md#replace-the-machines-access-key) ·
  <a id="when-enrolment-answer-is-refused"></a>[When `enrolment-answer` is refused](run-server.md#when-enrolment-answer-is-refused) ·
  <a id="for-a-starter"></a>[For a starter](run-server.md#for-a-starter) ·
  <a id="stored-secrets"></a>[Stored secrets](run-server.md#stored-secrets) ·
  <a id="an-access-key-needs-a-wall"></a>[An access key needs a wall](run-server.md#an-access-key-needs-a-wall) ·
  <a id="a-checkouts-labels"></a>[A checkout's labels](run-server.md#a-checkouts-labels) ·
  <a id="runs-started-by-another-system"></a>[Runs started by another system](run-server.md#runs-started-by-another-system) ·
  <a id="what-a-run-is-about"></a>[What a run is about](run-server.md#what-a-run-is-about) ·
  <a id="a-runs-policy-file"></a>[A run's policy file](run-server.md#a-runs-policy-file)
- **[Through a separate gateway](run-gateway.md)**: the run key, and how such a run starts and ends.\
  <a id="through-a-separate-gateway"></a>[Through a separate gateway](run-gateway.md#through-a-separate-gateway) ·
  <a id="the-run-key"></a>[The run key](run-gateway.md#the-run-key) ·
  <a id="a-machine-with-a-separate-access-key-behind-a-gateway"></a>[A machine with a separate access key, behind a gateway](run-gateway.md#a-machine-with-a-separate-access-key-behind-a-gateway) ·
  <a id="what-is-refused"></a>[What is refused](run-gateway.md#what-is-refused) ·
  <a id="how-a-run-ends-there"></a>[How a run ends there](run-gateway.md#how-a-run-ends-there) ·
  <a id="resending-through-the-gateway"></a>[Resending through the gateway](run-gateway.md#resending-through-the-gateway)
- **[Runs of a node pool](run-pool.md)**: how a machine runs a pool's runs, and what they share.\
  <a id="runs-of-a-node-pool"></a>[Runs of a node pool](run-pool.md#runs-of-a-node-pool) ·
  <a id="what-the-runs-of-a-pool-share"></a>[What the runs of a pool share](run-pool.md#what-the-runs-of-a-pool-share)
- **[Runs from a run code](run-code.md)**: what a run gets from Qory Apiary, its sessions, and the merge
  of the base.\
  <a id="the-run-key-from-a-run-code"></a>[The run key from a run code](run-code.md#the-run-key-from-a-run-code) ·
  <a id="what-the-run-takes-from-the-response"></a>[What the run takes from the response](run-code.md#what-the-run-takes-from-the-response) ·
  <a id="the-runs-harness"></a>[The run's harness](run-code.md#the-runs-harness) ·
  <a id="a-hidden-harness"></a>[A hidden harness](run-code.md#a-hidden-harness) ·
  <a id="a-run-of-several-sessions"></a>[A run of several sessions](run-code.md#a-run-of-several-sessions) ·
  <a id="a-codex-session-that-stops-for-its-model-key"></a>[A Codex session that stops for its model key](run-code.md#a-codex-session-that-stops-for-its-model-key) ·
  <a id="the-merge-of-the-base"></a>[The merge of the base](run-code.md#the-merge-of-the-base) ·
  <a id="the-verdict-of-a-session-that-does-not-judge"></a>[The verdict of a session that does not judge](run-code.md#the-verdict-of-a-session-that-does-not-judge) ·
  <a id="a-push-that-sets-a-member-that-qory-fills"></a>[A push that sets a member that qory fills](run-code.md#a-push-that-sets-a-member-that-qory-fills) ·
  <a id="work-on-a-persons-change-request"></a>[Work on a person's change request](run-code.md#work-on-a-persons-change-request)
- **[The build of the target's image](run-target-image.md)**: how a run builds the image it
  works in.\
  <a id="the-build-of-the-targets-image"></a>[The build of the target's image](run-target-image.md#the-build-of-the-targets-image)
- **[Commands of a work item](run-work-item.md)**: how a skill reads its work item and
  stores what it made.\
  <a id="commands-of-a-work-item"></a>[Commands of a work item](run-work-item.md#commands-of-a-work-item) ·
  <a id="hidden-characters"></a>[Hidden characters](run-work-item.md#hidden-characters) ·
  <a id="clone-a-destination"></a>[Clone a destination](run-work-item.md#clone-a-destination)
- **[What a run writes and pushes](run-push.md)**: the copy it works in, the push, the checks
  before it, and the outputs.\
  <a id="a-run-that-may-write-works-in-a-copy"></a>[A run that may write works in a copy](run-push.md#a-run-that-may-write-works-in-a-copy) ·
  <a id="the-push-step-of-a-write-run"></a>[The push step of a write run](run-push.md#the-push-step-of-a-write-run) ·
  <a id="the-head-check"></a>[The head check](run-push.md#the-head-check) ·
  <a id="the-outputs-of-a-session"></a>[The outputs of a session](run-push.md#the-outputs-of-a-session) ·
  <a id="a-fault-file-of-the-harness"></a>[A fault file of the harness](run-push.md#a-fault-file-of-the-harness) ·
  <a id="the-submit-program"></a>[The submit program](run-push.md#the-submit-program) ·
  <a id="the-report-of-a-push"></a>[The report of a push](run-push.md#the-report-of-a-push) ·
  <a id="the-plan-of-a-write-workflow"></a>[The plan of a write workflow](run-push.md#the-plan-of-a-write-workflow) ·
  <a id="the-scope-check-before-the-push"></a>[The scope check before the push](run-push.md#the-scope-check-before-the-push) ·
  <a id="the-check-for-keys-before-the-push"></a>[The check for keys before the push](run-push.md#the-check-for-keys-before-the-push)
- **[Tests, checks and hooks of a run](run-checks.md)**: the full suite, hooks between
  sessions, and the steps before a session.\
  <a id="the-full-suite"></a>[The full suite](run-checks.md#the-full-suite) ·
  <a id="hooks-between-sessions"></a>[Hooks between sessions](run-checks.md#hooks-between-sessions) ·
  <a id="agent-hooks"></a>[Agent hooks](run-checks.md#agent-hooks) ·
  <a id="the-notes-of-enrich-hooks"></a>[The notes of enrich hooks](run-checks.md#the-notes-of-enrich-hooks) ·
  <a id="the-steps-before-the-session"></a>[The steps before the session](run-checks.md#the-steps-before-the-session) ·
  <a id="a-work-item-that-needs-no-locked-check"></a>[A work item that needs no locked check](run-checks.md#a-work-item-that-needs-no-locked-check) ·
  <a id="a-later-session-of-a-workflow-with-steps"></a>[A later session of a workflow with steps](run-checks.md#a-later-session-of-a-workflow-with-steps) ·
  <a id="the-session-that-writes-the-locked-checks"></a>[The session that writes the locked checks](run-checks.md#the-session-that-writes-the-locked-checks) ·
  <a id="step-copies-on-a-mac"></a>[Step copies on a Mac](run-checks.md#step-copies-on-a-mac) ·
  <a id="qorys-temporary-folder"></a>[qory's temporary folder](run-checks.md#qorys-temporary-folder) ·
  <a id="the-route-to-qory"></a>[The route to qory](run-checks.md#the-route-to-qory)
- **[Reading and review sessions](run-reviews.md)**: the access of a workflow, review sessions,
  their findings, and the review after Verify.\
  <a id="read-workflows"></a>[Read workflows](run-reviews.md#read-workflows) ·
  <a id="a-reading-session-in-a-run-that-writes"></a>[A reading session in a run that writes](run-reviews.md#a-reading-session-in-a-run-that-writes) ·
  <a id="a-review-session-in-a-run-that-writes"></a>[A review session in a run that writes](run-reviews.md#a-review-session-in-a-run-that-writes) ·
  <a id="the-findings-of-a-run"></a>[The findings of a run](run-reviews.md#the-findings-of-a-run) ·
  <a id="a-review-after-verify"></a>[A review after Verify](run-reviews.md#a-review-after-verify) ·
  <a id="a-reviewer-with-no-valid-report"></a>[A reviewer with no valid report](run-reviews.md#a-reviewer-with-no-valid-report) ·
  <a id="the-cause-of-a-criterion-that-is-not-met"></a>[The cause of a criterion that is not met](run-reviews.md#the-cause-of-a-criterion-that-is-not-met) ·
  <a id="the-list-of-changed-check-files"></a>[The list of changed check files](run-reviews.md#the-list-of-changed-check-files)
