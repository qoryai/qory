# Running a session

`qory run` composes your agent's harness, then starts the agent on it, inside the
session of [Forager](https://github.com/qoryai/forager). Every connection the agent makes
goes through a proxy on your machine, Forager's gateway. The session is recorded.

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
program](#the-runtimes-program)). A run from a run code can also stop right
after the compose, such as with `workflow_not_in_harness` (see
[What the run takes from the response](#what-the-run-takes-from-the-response)), with
`read_needs_wall` or `read_needs_setup_outside` (see [Read workflows](#read-workflows)), or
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
from a copy: see [Read workflows](#read-workflows). The run stops when a mount of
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
  the stack proxy](#hosts-of-the-stack-proxy) and sets only the run configuration's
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
response](#what-the-run-takes-from-the-response). Any other run takes them from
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
session](#the-steps-before-the-session)), over https only, through the run's host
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
repository at that commit: see [What the run takes from the response](#what-the-run-takes-from-the-response).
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
works in a copy](#a-run-that-may-write-works-in-a-copy). A walled run whose home has a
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
does not judge](#the-verdict-of-a-session-that-does-not-judge)), through a gateway that
sends the run API address, turns the check on before session 1 also when its home has no
push checks: the check passes every POST that is no verdict, except that it also stops an
`/artifacts` POST that cannot be read. It passes the other POSTs until a later session's
home has push checks (see [A run of several sessions](#a-run-of-several-sessions)). A
walled run through a gateway that sends the run API address also turns the check on before
session 1 when a type of its composed `process.yaml` has a member with `x-qory-fill`, see
[A push that sets a member that qory fills](#a-push-that-sets-a-member-that-qory-fills).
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
  Codex session that stops for its model key](#a-codex-session-that-stops-for-its-model-key).
- `✗ the run stopped: access refused`, after the runtime's line: the gateway stopped the
  session because the model provider rejected a model key of the run, and either a model
  key of the run is usable, or no model key is usable, none is at its limit and a
  rejected key waits for its renewal, exit 1. qory closes the run `paused` with the
  reason `model_key_switch` and the runtime's exit status, and Qory Apiary can continue
  the run on a usable key, or once the key is renewed. A walled Codex run that gets its run
  configuration from Qory Apiary can start a new session instead, see [A Codex session that
  stops for its model key](#a-codex-session-that-stops-for-its-model-key).
- `✗ the run failed: the model provider rejected every model key`, after the runtime's
  line: the gateway stopped the session because the model provider rejected every model
  key of the run, exit 1. qory closes the run `failed` with the reason
  `model_key_unauthorized` and the runtime's exit status.
- `✗ the run was cancelled: qory run got SIGTERM, and <runtime> was stopped`, or
  `SIGINT`, when the signal came while the runtime ran: exit 1. A signal that comes after
  the runtime exited changes neither its line nor the exit status.
- `✗ the run was cancelled: it reached the time limit of <d>, and <runtime> was
  stopped`: exit 124 (see [Time limits](#time-limits)).
- `✗ the run was cancelled: qory run got SIGTERM before <runtime> started`, or
  `SIGINT`, when the signal came before the runtime started, such as during the compose:
  exit 1. The line contains `the agent` in place of `<runtime>` when qory had not read the
  runtime yet: when the signal came late in the run's open or during the fetch of the
  run's repositories, and when the compose failed after the signal.
- `✗ <fix>`, then `the run was cancelled during <step>:` and `the steps before <runtime>
  starts may take at most 30 minutes`: the steps before the agent's start ran past their
  limit of 30 minutes (see [Time limits](#time-limits)), exit 124. `<step>` is the step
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
[How a run ends there](#how-a-run-ends-there).

### At a terminal, or on pipes

At a terminal, the session runs on a pseudo-terminal. The runtime's interface works,
and its bytes are captured as well.

The session runs on pipes instead, and `qory` reads the runtime's structured output, when:

- `--headless` is given,
- there is no terminal, or
- an argument the runtime's descriptor lists as headless is given, such as `-p` for
  Claude Code. With it the runtime has no interface anyway, so
  `qory run claude -- -p '…'` needs no flag.

### Secret values in qory's lines

`qory run` keeps a mask list of the run's secret values. As it reads each value, it adds
the value to the list:

- the value of each `--env` variable and of each `wall.env` variable;
- the run code and the run key, from `--run-code-file`, `--run-key-fd`, `QORY_RUN_KEY`,
  the answer to the run code, or the registration through `gateway.server.via`;
- the values of `QORY_ACCESS_KEY_SECRET`, `QORY_SERVER_SECRET` and `QORY_RUN_KEY`, which
  qory reads as it starts, in every run;
- the access key's secret from `--access-key-secret-fd`, in every run, and from the
  `access-key-secret` file when qory signs its requests to the server with it;
- the password of the run's host proxy, of its push proxy, of its stack proxy, and of
  `wall.engine_proxy_file`;
- for a run given a run key or a run code, the query values of each harness source's URL,
  before qory fetches the source through the stack proxy;
- for a run whose gateway runs in the `qory run` process, the value of each credential of
  `gateway.credentials` whose `env` or `file` qory can read.

qory adds each line of a value with several lines too, without the spaces around it. It
prints `***` in place of:

- each value of the mask list, as it is, percent-encoded or JSON-escaped;
- the value of a URL query parameter named `X-Amz-Signature`, `X-Amz-Security-Token`,
  `Signature`, `sig`, `token` or `access_token`, its ASCII letters in any case;
- a whole key of a shape that Forager's mask package lists, such as a GitHub token that
  starts with `ghp_`, an Anthropic key that starts with `sk-ant-`, an AWS access key id
  that starts with `AKIA`, or the token after `Bearer `;
- a whole key of a shape that `mask.shapes` of `forager.yaml` adds, from the moment qory
  has read the file: the lines that qory prints before are masked with the default shapes
  only (see [Key shapes and credential names](#key-shapes-and-credential-names)).

It does so in qory's lines and errors, in the last error line, in the lines of the fetch
and of the compose, and in the lines that the fetch and the compose write into the run's
record. A value split across two writes is replaced whole: qory keeps back the end of
each write in which a value could start, until the next write or the end of the stream.
In the log of a step, in the lines of the machine step and on the status descriptor, qory
masks each line before and after it removes the terminal's escape sequences, so an escape
sequence inside a value or right before it does not stop the mask, unless the sequence ends
with a byte of the value: then the rest of the value can show. For
the value `fakevalue123`, the line `ESC [ fake ESC [ 0m value123`, without the spaces, leaves
`akevalue123`.
`qory run prepare`, `qory run prebuild-step` and `qory
run pool` mask their output too. Their mask lists contain no value of a run: there qory
replaces a URL's signature or token and a key of a listed shape, and in `qory run pool`
also the access key's secret and a key of a shape that the pool's `forager.yaml` adds.

`qory run resend`, `qory gateway`, `qory run register` and `qory run end` mask every line
that they print, on stdout and on stderr, Forager's lines among them, in the same way. The
mask list of each contains the values of `QORY_ACCESS_KEY_SECRET`, `QORY_SERVER_SECRET`
and `QORY_RUN_KEY`, the access key's secret from `--access-key-secret-fd`, and from the
`access-key-secret` file when qory signs its requests to the server with it, and the
values that the command reads:

- `qory run resend`: the run key from `--run-key-fd`, and the run key that qory kept for
  a run registered through `gateway.server.via`;
- `qory gateway`: the enrolment code from `gateway.server.enrolment_code_file`, and the
  value of each credential of `gateway.credentials` whose `env` or `file` qory can read;
- `qory run register`: the run key in the server's response.

qory run gives the list to Forager's session, which masks with it the agent's output, on
pipes and on a terminal, the output of the setup commands, the run's record,
`output.log` and `events.jsonl`, its events and its lines. The session masks each of
the agent's streams with a separate writer, so a value split across two writes of the
agent is replaced whole, also when one of qory's lines comes between them. qory passes
the session stdout and stderr as they are, so the agent's output is masked once. The
session adds the server's variables, the run's session secrets and the passwords of the
run's forwarders to the list, so qory masks those in its lines too; a forwarder's password
prints as `qory-proxy-password`.

A value of 8 bytes or more is masked wherever it appears, also where it is not secret:
with `--env DEPLOY_TARGET` set to `production`, the agent's line `deploying to
production` prints as `deploying to ***`. Not every masked value stops a push, see [The
check for keys before the push](#the-check-for-keys-before-the-push).

These are not masked:

- a value that neither qory nor the session reads: a credential that an adapter or an
  integration supplies, and the credentials of a separate gateway, which a run given a
  run key goes through, unless the key has a listed shape or one that `mask.shapes` adds;
- a token or a key that the agent, a setup command or a build step reads from a file or
  the network and then prints;
- a value printed in another encoding, such as base64;
- a value shorter than 8 bytes, since `***` would also replace ordinary text that contains
  it, a value longer than 4096 bytes that qory adds, and every value past the first 1024;
  the server's variables and session secrets, which the session adds, are masked up to
  16384 bytes;
- the parts of the run's record that Forager writes as they were given: the run's labels,
  the policy applied, a build's images and commit, the reason of the runtime's exit, the
  names of a refusal, and the setup script in the session's folder.

## The record

Each run is recorded on your machine, outside the checkout, in qory's state directory:
`~/.local/state/qory/runs/<checkout>-<hash>/<id>/`, or under `$XDG_STATE_HOME/qory` when
that is set; qory refuses a relative `XDG_STATE_HOME`. `<checkout>` is the checkout's
directory name, and `<hash>` the first 12 hex digits of the SHA-256 of its full path, with
links resolved. Each checkout has a separate folder. The state directory, its `runs`
directory and the checkout's folder are mode 0700: only you can open them.

A walled run whose read-write mount is your home folder or qory's state directory, or a
folder that contains either, such as `/`, stops before anything starts, and `qory run`
exits 2. The line starts `make the mount <folder> read-only, with :ro on --mount or in
wall.mounts`. A read-only mount is not compared. A walled run other than a write run from a
run code takes no read-write mount at all: see [A run that may write works in a
copy](#a-run-that-may-write-works-in-a-copy).

qory names the run's folder when the run ends:

```
qory run: the record is in /home/you/.local/state/qory/runs/app-3f9a1c0b7d2e/0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f
```

It holds:

- `events.jsonl`: one event per line.
- `output.log`: the lines of the run's steps and the session's bytes.

The record has `qory run`'s work before the agent starts as steps, each with its lines and
how it ended:

1. For a run from a run code given `--machine-steps-file <file>`, which a machine's start
   script passes, the step `start machine`, of kind `machine`, right after the run opens:
   one line per entry of the file, such as `start Docker  3.2 s`, and it ends `succeeded`.
   It is the run's first step. It starts when the earliest entry started, its `started_at`,
   and ends when the latest entry ended, so its time is the time the machine took to start.
   When Forager refuses a time, such as one ahead of this machine's clock, the step starts
   or ends when qory writes it.
   With a bad file the run has no such step, qory prints one line, and the run goes on. A
   name loses its terminal escape sequences, its control characters, its format characters
   other than U+200C and U+200D, and U+2028 and U+2029, and is cut to 100 characters.
2. When the run has repositories, the fetch, named after the run's repository, such as
   `fetch github.com/example-org/shop`, with `and 1 further repository` when there are
   two. A run from a run code has `and 1 read-only repository` in its place, and with read
   targets and no target, the step is `fetch 2 read-only repositories`. A run on a work
   branch adds the branch: `fetch github.com/example-org/shop at qory/wi_x`. A run whose
   documents have `access: read` starts at the head of the default branch, so its step is
   `fetch github.com/example-org/shop at its default branch`.
3. The compose, `compose the harness and install Claude Code`, or `… install Codex`. It is
   `compose the harness` when it installs no runtime, such as for a later session on a
   runtime that the run has installed, or when you name no runtime. The step ends once
   `qory run` has read the agent's launch from the composed home and, for Claude Code and
   Codex, installed the runtime's program (see [The runtime's
   program](#the-runtimes-program)).
4. For a walled run whose policy names its image by a reference pinned by digest, the
   image step, named after the reference. Forager first requests the image's manifest
   from its registry through the run's proxy, with the run's credentials: a `HEAD` of
   `/v2/<repository>/manifests/<digest>`, over https, or over http for a registry on
   loopback. Then the engine runs `docker pull` of the image, also when it holds the
   image by that digest, and Forager checks that the image's user is not root. The
   run's policy must allow the registry's host; for a registry on your machine or a
   private address, `gateway.egress.allow` of `forager.yaml` must list the host by name
   too. A host the run's proxy denies fails the step with Forager's line `Allow <host>
   in the node's policy, and in the server's policy for a run from a server.` With
   `wall.engine_proxy_file`, the pull goes through the run's proxy: see [The
   wall](#the-wall). The setup and the agent then start from that image.

Forager's steps of the session's start come next, such as `join session 1`. In the setup
step `prepare`, a run whose image has a copy of the repository prints the files that the copy
adds to the working folder, their size and the time the copy took:
`qory run prepare: 1,204 files, 38 MB, 44.4s`. Each line
the fetch or the compose prints on stderr is in that step's lines too. A fetch or a
compose that fails ends `failed` with the exit status of `qory run`, and its log ends with
the error. An image step that fails ends `failed` with -1, and its last line is
Forager's error. A step that fails once the run is stopped, or out of time, ends
`cancelled`.

After the agent, a walled run that may write in a repository and has no run code has the step `copy work out`,
of kind `copy`, around the git session, while the run is open: see [A run that may write
works in a copy](#a-run-that-may-write-works-in-a-copy). The step's log has the lines of the git
session's container, and no other step starts inside it. It ends `succeeded` with 0 when the git session
exits 0 within its limit. It ends `cancelled` with -1 when a stop cuts the session. Otherwise it ends `failed`
with the git session's exit status, or with -1 when the session has none to show, such as one
that did not start or one that reached its time limit. Unless it ends `succeeded`,
its last line is the error line, with `the run's copy` in place of each path of the copy.
A run that the gateway closed during the agent's session, a run whose agent's join returned an
error, a run whose step `copy work out` could not start, and a run whose wall removes the agent's
container only at the close have no such step: their git session runs after the close.

After an agent session that succeeded, this step sets how the run closes. A step that ends
`failed` closes the run `failed` with the step's exit code, and `qory run` exits 1. A step that
ends `cancelled` closes the run `cancelled` with the reason `interrupted`, exit 1.

An image step that fails ends the run before the agent starts, and `qory run` exits 1
with one line, the fix first. An image its registry does not have closes the run
`failed` with the reason `image_missing`, and an image whose user is root, or a user
that cannot be checked for root, with `image_user_root`:

```
qory run: push the image to its registry, or select another image in the run's policy: the image <reference> is not in its registry (image_missing)
qory run: set USER in the image to a user other than root that its /etc/passwd lists, or select another image in the run's policy: <Forager's reason> (image_user_root)
```

A check of the image's manifest that gets 401 or 403 from the registry, its token realm
or the run's proxy closes the run `failed` with `image_access_denied`. A check that gets
429 from one of them closes it with `image_rate_limited`. A check that does not reach the
registry or its token realm closes it with `image_registry_unreachable`: a host name that
does not resolve, a connection refused or reset, a TLS handshake or certificate that
fails, or a timeout. After a 429, a status of 500 or above or no answer, the check is made
again for up to 2 minutes first. The line is Forager's reason, which starts with the fix and contains
the image's reference, with its first letter in lower case:

```
qory run: <Forager's reason> (image_access_denied)
qory run: <Forager's reason> (image_rate_limited)
qory run: <Forager's reason> (image_registry_unreachable)
```

Any other failure closes the run `failed` with `no_session`:

```
qory run: run again: the fetch of the run's image failed: <Forager's error>
```

For a run from a run code, the code is used by then. The lines of `image_missing` and
`image_user_root` end with `; the code is used`. The lines of `image_access_denied`,
`image_rate_limited` and `image_registry_unreachable` end with `; the code is used, so
start the stage again from the work item in Qory Apiary`. Any other failure says:

```
qory run: The fetch of the run's image failed: <Forager's error>; the code is used
```

`qory run resend` sends a finished run's record to the server again: after a Forager process
that died, or a server that was away. See [Resending a run's record](#resending-a-runs-record).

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
wall](#an-access-key-needs-a-wall).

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
another machine, as in [Through a separate gateway](#through-a-separate-gateway).

### When to run without a wall

If you start the agent yourself on your machine, a run without a wall is fine. There, an
agent you start without qory can reach your credentials too.

If nobody watches the run, such as a run that a work item or a schedule starts, run it
with a wall. With a run code, qory needs a wall, or the run stops before the agent starts,
with `read_needs_wall` or `write_needs_wall` (see [Read
workflows](#read-workflows)). Text the agent reads, such as an issue, a web page or a
file, can contain instructions that make the agent act against you (prompt injection).
Without a wall, such an agent can read every credential stored on this machine, and a
program that ignores the proxy reaches any host. To run with a wall, see [Behind a
wall](#behind-a-wall) and [The wall](#the-wall).

## forager.yaml

One optional file defines what Forager does on this machine:
`~/.config/qory/forager.yaml`. It lives beside your `qory.yaml`, and nowhere else. So a
repository cannot set it. It has five sections beside `apiVersion`: `gateway`, the
proxy's policy, the server, the credentials, the tools, the integrations and the limits of
each run; `session`, this instance and what applies to every run; `wall`, the
container; `pool`, what a node pool runs by (see [Runs of a node pool](#runs-of-a-node-pool));
and `mask`, the key shapes to mask beside the default ones. The file also has two keys beside
`apiVersion`: `machine`, the adapter that made this machine, and `credential_variables`,
the variables of a session that hold a credential. [Key shapes and credential
names](#key-shapes-and-credential-names) describes `mask` and `credential_variables`. `gateway.listen`, `gateway.tls` and
`gateway.server.enrolment_code_file` are `qory gateway`'s: `qory run` does not use them, and stops with an error when
`gateway.server.enrolment_code_file` is set. See [the gateway as a service](gateway.md).

`gateway.server.via` reaches the server through a gateway, on a machine whose node goes
through one; a runner whose starter registers its runs needs no such setting: see
[Through a separate gateway](#through-a-separate-gateway).

```yaml
# ~/.config/qory/forager.yaml
apiVersion: qory.dev/v1alpha1
gateway:
  egress:                  # what the runtime may reach; enforce denies the rest
    mode: enforce          # or observe: record everything, deny only what deny lists
    allow: [api.anthropic.com, api.example.com, github.com, "*.github.com"]
    deny: [gist.github.com]                # denied in either mode, whatever allow lists
    paths:                                 # the paths a run may request on a host; qory needs a wall
      api.example.com: ["/v1/*"]
  server:                  # the server every run reports to; optional
    url: https://apiary.example           # a scheme and a host, nothing after
    access_key_id: ak_0123456789abcdef    # this machine's access key; its secret is not in this file
    apiary_public_key:                    # the server's key, which signs every answer
      - {alg: ed25519, public_key: mptNqtgGKgLhLZxmOGfpBQkdeBNH7QN3Qs9ETNumy8Q}
    # via: {url: https://gateway.example:8443}   # reach the server through a gateway
  credentials:             # tokens the proxy sets on requests; a run's policy selects them
    model:                                # a model key, kept outside the container
      env: CLAUDE_CODE_OAUTH_TOKEN        # or file: an absolute path; or adapter: a program
      format: anthropic-messages          # the API the endpoint serves
      endpoint: https://api.anthropic.com # the key goes to this host alone
      auth: {scheme: bearer, oauth: true} # or header with header, or basic with username
    tracker:                              # a token for other hosts
      env: TRACKER_TOKEN
      hosts: [api.example.com]
      auth: {scheme: header, header: X-Api-Key}
      paths: [/v1/*]                      # where on its hosts the token goes; optional
  integrations:            # programs that mint a credential; optional
    github:                               # qory-github, found on the PATH
      settings: {app_id: 123456, private_key_file: /etc/qory/github-app.pem}
  run_limits:              # the limits of each run; optional
    connections: 256                      # open at once, 1 to 65536
    requests_per_second: 50               # 1 to 10000
    burst: 200                            # requests at once after a pause, 1 to 100000
  stack_hosts: [git.example.com]          # the hosts each run's stack proxy reaches; optional
  lock_memory: true        # Linux only: keep the gateway's memory out of swap; optional
session:
  instance:                # optional
    name: build-01         # how the server shows this machine; the host name by default
  run:                     # optional
    timeout: 5h30m         # stop the agent this long after it starts
    stop_signal: SIGINT    # requests it to stop; the runtime's descriptor's, else SIGTERM
    stop_grace: 30s        # between that signal and SIGKILL; 10s
    inactivity: 90m        # stop a session that shows no progress this long; no limit unless set
wall:                      # start the runtime in a container; optional
  adapter: docker
  image: example.com/agent@sha256:…     # the runtime and your toolchain, FROM Qory's
  env: [NODE_ENV]                       # names; nothing else of your environment goes in
  memory: 14g                           # at most 14 GB of memory; also cpus, pids_limit, shm_size; optional
```

Without `gateway.egress`, everything the runtime reaches is allowed and recorded. A
`forager.yaml` that does not read means no run. Behind a wall, the runtime reaches your
machine or a private network address, such as `10.0.0.5`, only for a host that
`gateway.egress.allow` of this `forager.yaml` lists by name. Through a separate gateway, the
rule covers the gateway's machine, and the list that counts is `gateway.egress.allow` of the
gateway's `forager.yaml`. See [The gateway's machine and private
addresses](gateway.md#the-gateways-machine-and-private-addresses).

`machine`, beside `apiVersion`, is the adapter that made this machine, such as `aws-ec2`,
or `none`: 1 to 64 of a-z, 0-9 and -, the first a letter. `qory run` passes it to Forager,
which reports it as `machine` in `dev.qory.run.started`; without it, `run.started` has no
`machine`. Any other value stops every command that reads `forager.yaml`. `qory config`
lists it.

### Key shapes and credential names

A **key shape** is the form of one kind of key, such as a GitHub token: `ghp_` and at
least 36 letters and digits. qory and Forager print `***` in place of each key of a shape they
know, whether or not the run knows the key (see [Secret values in qory's
lines](#secret-values-in-qorys-lines)). Forager's mask package lists the default shapes.
To mask the keys of another vendor, add the vendor's shape to `mask.shapes`. To tell the
harness which variables of a session hold a credential, add their names to
`credential_variables`. Both are lists that only add: neither removes a default shape or a
name of the runtime.

```yaml
# ~/.config/qory/forager.yaml
mask:
  shapes:                  # key shapes to mask beside the default ones
    - name: acme-key       # lower-case letters and digits, in parts joined by -
      prefix: ck_          # the text each key starts with
      any_case: false      # true: the prefix's letters in any case
      blank: false         # true: 1 to 16 spaces or tabs after the prefix
      word_start: true     # true: no letter, digit or _ right before the prefix
      alphabet: A-Za-z0-9  # the characters of the rest of the key, as ranges and characters
      min: 20              # at least this many of them, 8 or more
      max: 64              # the most of them that one find covers
credential_variables: [ACME_API_KEY, CLOUD_*]   # a variable's name, or a prefix that ends in *
```

- Each entry of `mask.shapes` has the eight members of the example, and no other. qory
  checks each entry against Forager's `key-shapes.schema.json`. An entry with a name of a
  default shape, a name twice, or more shapes than the 64 that a masker takes, the default
  ones included, stops every command that reads `forager.yaml`, with an error that starts
  with the fix and contains the file's path. The error names the entry, such as
  `mask.shapes[1]`, or its member, such as `mask.shapes[1].prefix`, and prints no name,
  prefix or alphabet from the file, since one may be a key written by mistake.
- `qory run`, `qory run resend`, `qory run register`, `qory run end`, `qory gateway` and
  `qory run pool` mask the added shapes, from the moment they have read
  `forager.yaml`. A line that one of them prints before is masked with the default shapes
  only. `qory run` masks with the shapes of its first read of `forager.yaml` until it ends,
  also when `mask.shapes` changes in the file during the run. Every other command that reads
  `forager.yaml`, such as `qory config`, masks the added shapes in its last error line.
  `qory run pool` masks with the
  shapes of its `forager.yaml`; each run of the pool masks with the shapes of the runs'
  `forager.yaml`, in `pool.run_config`.
- `qory gateway` on another machine masks its lines with the `mask.shapes` of that
  machine's `forager.yaml`. The run's machine masks the session, and writes
  `key-shapes.json`, with the `mask.shapes` of the run machine's `forager.yaml`. To mask a
  key on both machines, add its shape to both files.
- When `mask.shapes` adds a shape, each session gets `key-shapes.json`, with the added
  shapes alone, mode 0444, beside `inputs.json` in the composed home, and `inputs.json`
  has `qory.key_shapes` (see [What the run takes from the
  response](#what-the-run-takes-from-the-response)), so the harness's checks match keys of
  those shapes too. Without an added shape there is no file.
- Each entry of `credential_variables` is a variable's name, or a prefix that ends in
  `*`, such as `CLOUD_*`, which covers each variable whose name starts with `CLOUD_`.
  Another form stops every command that reads `forager.yaml`, and so does an entry that a
  default or an added key shape matches, such as a key pasted by mistake: that error prints
  no entry, and the error of another form prints the entry with `***` in place of a key.
  Each session's
  `inputs.json` has the entries in `qory.credential_variables`, with the variables that the
  descriptor of the session's runtime lists for its credentials, such as
  `ANTHROPIC_API_KEY` for Claude Code, and the names of the run's session secrets.
- `qory config` lists both: `mask.shapes` with the names of the added shapes, and
  `credential_variables` with its entries.

## Runtimes

`qory run` runs whichever runtime it composes the harness for. Nothing in `forager.yaml`
is particular to one runtime.

Forager's session reads what it needs to know about a runtime from a **descriptor**. A
descriptor is a file of data, in the format of the [Forager
contract](https://github.com/qoryai/forager/blob/v0.7.0/contracts/forager/v1/README.md#the-runtime).
It says:

- how the runtime's hooks are installed,
- what its output means as events,
- which signal asks it to stop,
- which variables hold its model key: see [The model key](#the-model-key).

Forager ships the descriptor for Claude Code. `~/.config/qory/runtimes/<runtime>.yaml`
describes another runtime, or replaces the one shipped.

A runtime that nothing describes still runs. The run, its log and its egress are
recorded. The session's events are not.

### The runtime's program

Every run of a runtime whose Forager descriptor has an `install` block, Claude Code, the
runtime `claude`, and Codex, the runtime `codex`, walled or not, installs the runtime's
program on the machine before its session starts: in the compose step, after the
compose, and before the image step. A run of another runtime installs nothing. qory
reads the block in Forager's `runtimes.json`: `install.source`, the npm package and the
dist-tag of its newest version; `install.platforms`, the package and the version suffix
of each platform's build, in the order written; and `install.layout`, the program's
path, and for Codex the folder that qory extracts whole and the files that folder must
contain, by platform where a platform's files differ. A descriptor in
`~/.config/qory/runtimes` does not change the block. The agent image contains no
runtime.

The build is the one for the platform the session runs on. A walled session runs in a
container, also on a Mac, so it gets the Linux build for the machine's processor,
`linux/amd64` or `linux/arm64`. A session with no wall gets the build for your machine:
on a Mac, `darwin/arm64` for Apple silicon and `darwin/amd64` for Intel.

A run of several sessions installs each runtime once, before the first session that runs
it (see [A run of several sessions](#a-run-of-several-sessions)).

The session starts the installed program,
`<runtimes>/<runtime>/<version>/bin/<runtime>`, such as
`<runtimes>/claude/2.1.320/bin/claude`. A Mac build is in
`<runtimes>/<runtime>_darwin_<arch>/<version>/`, such as
`<runtimes>/claude_darwin_arm64/2.1.320/`, so on a Mac the walled and the unwalled runs
of one version each have their build. In the rest of this section,
`<runtimes>/<runtime>/` stands for that folder too. Behind a wall, Forager mounts the
version's folder read-only at `/qory/runtime/<runtime>`, so the agent starts
`/qory/runtime/claude/bin/claude` or `/qory/runtime/codex/bin/codex` and cannot change
it, and the session's `dev.qory.session.started` has the installed version as
`runtime_version`. Forager sets `DISABLE_AUTOUPDATER=1` for Claude Code, so it does not
update itself, and its launch of Codex turns off Codex's update check.

The version's folder of Codex is the whole folder
`package/vendor/<x86_64 or aarch64>-unknown-linux-musl/` of its npm build, or
`package/vendor/<x86_64 or aarch64>-apple-darwin/` for a Mac, in that folder's layout:
`bin/codex`, with `bin/codex-code-mode-host`, `codex-path/rg`, `codex-package.json` and,
in a Linux build, `codex-resources/bwrap` beside it, as npm's build places them. Behind a
wall, `codex exec` runs with `--sandbox danger-full-access` and
`--config approval_policy="never"`.

The program comes from the runtime cache of the instance's registry when the machine has
one, and from npm otherwise:

- A run that `qory run pool` starts installs from the pool's registry, the host of
  `pool.registry` in the pool's `forager.yaml`. `qory run pool` writes the host after the
  run code, see `--run-code-file`. The host is only letters, digits, `.` and `-`, with an
  optional port from 1 to 65535. `qory run pool` checks `pool.registry` when it starts,
  and stops before it claims a run when the host of the image name is another:

  ```text
  qory run: Set pool.registry to an image name on a host of letters, digits, . and -
  The registry's host is not a host of letters, digits, . and -
    with an optional port from 1 to 65535: "registry.example:0"
  ```

  With a registry, `qory run pool` also checks `gateway.server.url`, the address it writes
  after each run code as the instance's, and stops before it claims a run when the address
  is not `https`, or `http` on loopback, with a host and an optional port alone:

  ```text
  qory run: Set gateway.server.url in forager.yaml to an https URL of a host and an optional port alone
  The address of Qory Apiary is not an https URL of a host and an optional port alone:
    "https://bad_host.example"
  ```

  `qory run` takes the same host from the run-code file only. The registry's host decides
  which program of the runtime the agent runs, so the run-code file is as trusted as the
  code that runs.
- Any other run installs from the host of `pool.registry` in the run's `forager.yaml`.
  A run with no wall on a Mac installs from npm instead: the registry's runtime cache has
  the Linux builds alone.
- Without either, the run installs from npm, `registry.npmjs.org`.

A walled run, and a run from Qory Apiary, reads through the run's host proxy. A run on a
person's machine, with no wall and not from Qory Apiary, sends its requests directly
over HTTPS. A request follows no redirect, except that a request to npm follows one to
the same scheme and host.

A request waits at most 30 seconds to connect and 30 seconds to finish the TLS handshake,
60 seconds for the response's headers, and 60 seconds for the next byte of a response's
body. A run stops with the error of the request that waited longer,
for example:

```text
qory run: Run again
The download of claude 2.1.320 stopped:
  the response sent no byte for 1m0s
```

From the registry, with a token for `repository:shared/runtimes/<runtime>:pull`, `qory
run` reads, in this order:

1. `shared/runtimes/<runtime>:newest`, and the manifest of the run's platform by its
   digest;
2. `shared/runtimes/<runtime>:<version>`, the version in the manifest, which must have
   the same digest, and the manifest by its digest again;
3. the manifest's one layer, npm's tarball of the platform's build, by its digest, when
   the version's folder does not exist. For Codex, that is the tarball of
   `@openai/codex@<version>-linux-x64` or `-linux-arm64`.

The layer must match its size, its sha256 digest, and npm's sha512 checksum in its
annotation `dev.qory.runtime.integrity`. Its annotation `dev.qory.runtime.signatures`
contains npm's signatures of that checksum, a JSON array of `{"keyid": "<keyid>",
"sig": "<sig>"}` in npm's order, which qory checks as [npm's
signature](#npms-signature) says. The array has 1 to 16 entries, each with the members
`keyid` and `sig`, by those exact names, once each, and no other member: non-empty
strings, the `keyid` of at most 128 bytes with no control character, the `sig` of at
most 1 KiB. A layer without the
annotation, or with another form, stops the run with `Ask Qory Apiary's instance admin
to check the registry's runtime cache`. If the registry returns 503 or 429, or the request gets no
response, `qory run` sends the same request again after 2, 4 and 8 seconds, then every
15 seconds, or after the response's `Retry-After` up to 30 seconds. The registry returns
503 while it fills its cache of a new version. Only the end of the run
stops the tries: `qory run` sends the request again until the registry returns the file, or
until the steps before the agent's start pass their limit of 30 minutes, you cancel it
(SIGINT) or it gets SIGTERM. At the first
retry, and every 5 minutes after that, `qory run` prints one line on stderr, with the
status of the last response, or `no response`:

```text
qory run: registry.example.com has not returned Claude Code (503); check pool.registry
```

A run that ends while it waits ends as a run does before its session starts: at the limit
of 30 minutes with `the run was cancelled during the install of the runtime:` and exit
124, and at SIGINT or SIGTERM with `the run was cancelled: qory run got SIGTERM before
claude started` and exit 1.

When the connection breaks in the middle of a download through the run's host proxy, from the
registry or from npm, or npm sends no response, the install runs again after 1, 2 and 4
seconds, then every 8 seconds, for up to 2 minutes. `qory run` prints one line:

```text
qory run: a download failed; trying again for up to 2 minutes
```

When the registry returns 401 with a Bearer challenge, `qory run` gets a token from the
challenge's realm. The realm must be the token route of the Qory Apiary instance that
the run uses: the scheme, host and port of the instance's address, then the path
`/registry/token`. The instance's address is the `apiary <url>` line of the run-code file
for a run from a run code, which `qory run pool` writes from its `gateway.server.url`;
otherwise it is `gateway.server.url` in the run's `forager.yaml`. When a run has both, the
run-code file's line is the address, and it has no path: an address with a path stops the
run with `Set gateway.server.url in forager.yaml to an address with no path`, and so does
`qory run pool` at its start. The registry's host is never the realm, since the
instance does not start with the same host for both. A realm with another scheme, host, port or
path stops the run with:

```text
qory run: Ask Qory Apiary's instance admin to put the registry's token realm at https://apiary.example.com/registry/token
The registry's token realm is
  https://registry.example.com/registry/token,
  and the instance's token route is https://apiary.example.com/registry/token.
```

A run from a run key or a run code prints the lines after the first alone:

```text
qory run: the registry's token realm is
  https://registry.example.com/registry/token,
  and the instance's token route is https://apiary.example.com/registry/token
```

A run with no address of the instance takes no realm. Its install stops with:

```text
qory run: Set gateway.server.url in forager.yaml to the address of Qory Apiary
The pool's forager.yaml sets no gateway.server.url, so qory cannot check the registry's token realm https://apiary.example.com/registry/token.
```

A run from a run key or a run code prints the second line alone, and when that line is
longer than 100 characters with `qory run: `, it goes on after its first comma on an
indented line:

```text
qory run: the pool's forager.yaml sets no gateway.server.url,
  so qory cannot check the registry's token realm https://apiary.example.com/registry/token
```

A run that starts from a run key has no `gateway.server` section in the `forager.yaml`
it reads, so it stops there when its `pool.registry` or run code sets a registry. Any
other status stops the run at once. A registry whose cache never held the runtime
stops the run with:

```text
qory run: Check that the instance's registry reaches the publisher of claude, then run again
The registry has never held claude and could not fetch it:
  shared/runtimes/claude:newest returned 404.
```

From npm, `qory run` reads, in this order, for Claude Code:

1. `/-/package/@anthropic-ai/claude-code/dist-tags`, whose `latest`, the block's
   `install.source.dist_tag`, is the version;
2. `/@anthropic-ai/claude-code-linux-x64/<version>`, or `-linux-arm64`, `-darwin-arm64`
   or `-darwin-x64` for the other platforms, whose `dist.integrity` is the sha512
   checksum and whose `dist.tarball` is the tarball, which must be on
   `registry.npmjs.org`;
3. the tarball, when the version's folder does not exist.

For Codex, npm publishes each platform's build as a version of the same package, so
`qory run` reads `/-/package/@openai/codex/dist-tags`, then
`/@openai/codex/<version>-linux-x64`, or `-linux-arm64`, `-darwin-arm64` or
`-darwin-x64`, then its tarball, with the same checks.

#### A pinned version

A stack pins the version of a runtime with `runtimes`, in its `qory-stack.yaml` or in the
harness section of the checkout's `qory.yaml`, whose pin of a runtime wins
([the harness contract](../contracts/harness/v1/README.md#the-stack)):

```yaml
runtimes:
  codex:
    version: 0.167.2
```

With a pin of the run's runtime, `qory run` installs that version, and reads neither the
registry's `newest` nor npm's dist-tags:

- From the registry, it reads `shared/runtimes/<runtime>:<version>`, then the manifest of
  the run's platform by its digest, then the layer, with the same checks. The
  registry returns 503 while it fetches a version it does not have yet, and `qory run`
  waits for it as for `newest`.
- From npm, it reads `/@anthropic-ai/claude-code-linux-x64/<version>`, or
  `/@openai/codex/<version>-linux-x64`, or the build of the run's platform, then the
  tarball, with the same checks.

A runtime that the stack does not pin installs its newest version. When the registry
returns 404 for the version's tag, or npm returns 404 for the version's document, the
run stops before its session. A run on a person's machine prints the fix, with the name
of the file that pins the version, then the cause. When the pin comes from a base fetched
over git, the fix shows the checkout's `qory.yaml` or `harness.yaml`, because the base's
file is in a cache clone; a pin in that file wins over the base's:

```text
qory run: Set runtimes.codex.version in qory.yaml to a version the registry has.
  The registry has no codex 0.167.9.
```

A run from a run key or a run code prints the cause alone:

```text
qory run: the registry has no codex 0.167.9
```

#### npm's signature

Before it uses a version, from npm or from the registry, `qory run` checks npm's
signature of it. npm signs `<package>@<version>:<checksum>`, such as
`@openai/codex@0.170.0-linux-x64:sha512-<checksum>` or
`@anthropic-ai/claude-code-linux-arm64@2.1.320:sha512-<checksum>`, with ECDSA P-256 and
SHA-256. qory has npm's public keys built in, from
<https://registry.npmjs.org/-/npm/v1/keys>, and never fetches them. From npm, the
signatures are `dist.signatures` of the version's document: 1 to 16 entries, each with
the members `keyid`, at most 128 bytes with no control character, and `sig`, at most
1 KiB, by those exact names, once each; qory ignores other members. One signature by a
key that qory has and that has not expired must verify. Otherwise the run stops before
it reads the tarball:

- no signature, or a signature that does not verify:

  ```text
  qory run: Check the source of codex's releases.
    npm's signature of codex 0.170.0 does not verify.
    The key is SHA256:<keyid>.
  ```

- only keys that qory does not have: a newer qory has npm's new key.

  ```text
  qory run: Update qory.
    npm signed codex 0.170.0 with a key this qory does not have.
    The key is SHA256:<keyid>.
  ```

- only keys that expired: a newer version of the runtime is signed by npm's current key.
  With a pinned version, the fix is to pin a newer one:

  ```text
  qory run: Pin a newer version of codex.
    npm signed codex <version> with a key that expired on 2025-01-29.
    The key is SHA256:<keyid>.
  ```

  With no pin, the fix is to check where the release comes from, npm or the registry's
  runtime cache:

  ```text
  qory run: Check the source of codex's releases.
    npm signed codex <version> with a key that expired on 2025-01-29.
    The key is SHA256:<keyid>.
  ```

A version's folder that an earlier run installed is used only after the same check.

With no pin, `qory run` reads the registry's `newest`, or npm's `latest`, on every run,
and keeps no other record of the newest version: once either moves, the next run installs the new
version. On this path, `dist.integrity` comes from a document on the same host as the
tarball, so it too guards against corruption, not against a compromised host.

With no registry and a walled agent, qory needs npm's host in the run's policy. When
the run's proxy returns 403 or 407 to the CONNECT to `registry.npmjs.org`, `qory run`
stops with:

```text
qory run: Set up the instance's registry for this machine, or allow registry.npmjs.org in the run's policy.
The run's proxy returned 403 to the CONNECT to registry.npmjs.org:443.
```

`qory run` keeps each version in `<runtimes>/<runtime>/<version>/`. For a run that `qory run
pool` starts, `<runtimes>` is `runtimes` in the pool's folder, which every run of the pool
shares. For any other run, `<runtimes>` is `<state>/runtimes`, where `<state>` is
`$XDG_STATE_HOME/qory`, or `~/.local/state/qory` without `XDG_STATE_HOME`. The folder
contains `bin/<runtime>`, mode `0755`, and `integrity`, the checksum of the tarball it
came from. For Codex, it also contains the other files of Codex's folder in the tarball.

1. When the version's folder exists, the run uses it and reads no tarball: a later run
   on the same machine with the same newest version downloads nothing. A version's
   folder of Codex without `bin/codex-code-mode-host`, `codex-path/rg` or, in a Linux
   build, `codex-resources/bwrap`, each a file of at least 1 byte that everyone can read
   and run, stops the run with `Remove the version's folder once no run uses it, then
   run again`.
2. Otherwise qory reads the tarball into a temporary file in `<runtimes>/<runtime>/`, at
   most 1 GiB, and checks it against the checksum before it extracts anything. For
   Claude Code, it extracts only the program's entry `package/claude`, a regular file of
   at most 1 GiB, to `bin/claude` in a temporary folder; no other entry is written, and
   a link at the program's entry stops the run. For Codex, it extracts each entry of the
   platform's folder below `package/vendor/` to the same path below a temporary folder,
   and no entry outside that folder. Each entry is a folder, mode `0755`, or a regular
   file of at most 1 GiB, mode `0755` when its mode in the tarball lets anyone run it
   and `0644` otherwise; `bin/codex`, `bin/codex-code-mode-host`,
   `codex-resources/bwrap` and `codex-path/rg` are always `0755`. A link, a hard link, a
   path with a `.` or `..` segment, an entry twice, a file `integrity` at the folder's
   top, more than 10,000 entries, or no `bin/codex` stops the run with the fix line
   `Check the source of codex's releases.` A missing or empty
   `bin/codex-code-mode-host`, `codex-path/rg` or, in a Linux build,
   `codex-resources/bwrap` means that Codex moved its files, and stops the run with
   `Update qory.`, then `The tarball of codex <version> has no` and the missing file on
   the next line. The tarball may unpack to at most 4 GiB. qory then renames the
   temporary folder to the version's folder, so a folder at that path is always a
   complete install.

Every session of the run uses that one version, and the run holds the version's folder
until it ends. Each install removes, in `<runtimes>/<runtime>/`, the folders of versions
older than the version it installs that no run holds, and the temporary entries `.download-*` and
`.install-*` that no run is writing. It removes a version's folder only when the folder
has the shape of an install: `bin/<runtime>` and `integrity`, both regular files, in a real
`bin` folder. A folder with another content, such as one that a person made, stays. It
follows no link, and removes no other entry. A run takes its hold, and an install looks
for what to remove, only while it has the lock `<runtimes>/<runtime>/.lock`, so a run that
starts during an install keeps its version. Each run holds its version with a shared
lock on `<runtimes>/<runtime>/.hold-<version>`, which ends when the run ends.

A run that `qory run` killed may leave its container running without a hold. The install
lists the mounts of the engine's running containers (`docker ps`, then `docker inspect`,
through the wall's command in `forager.yaml`, else `docker`) and keeps each version's
folder that a mount is, contains or lies in. A machine with no such program has no
running container. When the program fails in another way, the install removes no
version's folder. An install of a Mac build does not list the mounts, since no container
runs that build.

Two runs that need the same version do not both read its tarball. The run that finds no
folder takes the lock `<runtimes>/<runtime>/.lock-<version>` and reads the tarball; the
other waits for that lock, as long as the limit of the steps before the agent's start
allows, and then uses the folder. The
lock `.lock` is not held during a download.

Forager checks only the version's folder, so before an install, `qory run` checks the
runtimes folder and `<runtimes>/<runtime>` too. A link at either stops the run with
`Replace <path> with a folder`. A `<runtimes>/<runtime>` that existed and a runtimes folder
that its group or others can write stop the run with `Run chmod go-w <path>, then run
again`, since they could replace a version's folder. A folder that `qory run` makes is set
to mode 0755. A runtimes folder or `<runtimes>/<runtime>` that neither root nor the user of
`qory run` owns stops the run with `Give <path> to root or to the user that runs qory`. qory checks no folder above the runtimes folder, since a shared one such as
`/tmp` is writable by others.

Once the program is installed, `qory run` prints one line, which is in the compose step's
lines too:

```text
qory run: installed claude 2.1.320
```

If the install fails, no session starts and `qory run` exits 1 with the error, whose first
line is the fix. The compose step's log ends with the error, and the step ends `failed`
with 1; the run then closes `failed` with `runtime_install_failed` and -1. When the run's
host proxy did not open, it closes with `no_session`. A run from a run key
or a run code, which Qory Apiary started, prints the cause alone, with no fix line, its
first letter in lower case. A long value in a cause, such as a URL, a checksum or a path
in a tarball, is on a separate indented line:

```text
qory run: the tarball of claude 2.1.320 does not match the checksum
  sha512-<checksum>
```

If the run's gateway returns 403 to a request of the install, the error ends with the
lines of the response body that start with `qory: `, unchanged. Other text of the body is
left out. A run from a run code shows:

```text
qory run: shared/runtimes/claude:newest returned 403; the code is used
qory: egress to registry.example:443 denied by the gateway: to reach the gateway's machine or a private network address, list the host itself, not a *. pattern, in the allow list of the node's policy, and allow it in the run's policy; the gateway reaches either only for such a host, and never a link-local or cloud metadata address
```

A tarball that does not match its sha512 checksum stops a person's run with:

```text
qory run: Check the source of claude's releases.
  The tarball of claude 2.1.320 does not match the checksum
  sha512-<checksum>.
```

A version's folder that was not installed from the tarball with the release's checksum
stops the run with:

```text
qory run: Remove the version's folder once no run uses it, then run again
<runtimes>/claude/2.1.320
  was not installed from the tarball with the checksum
  sha512-<checksum>
```

## Hosts a module declares

A module declares the hosts it reaches, under `egress` in its manifest. The compose
unions them into the report, together with the hosts the runtime declares.

Forager reports them as `harness_hosts` in `dev.qory.run.policy_applied`, for a
receiver to compare with the policy. They decide nothing. The policy alone defines what
the runtime reaches.

## Time limits

A denied connection is recorded, and the session goes on. Only a time limit or an
inactivity limit you set ends a session (see [The inactivity limit](#the-inactivity-limit)).

Set the time limit with `--timeout 5h30m`, or with `session.run.timeout`. The limit counts from the
agent's start, so it covers the agent's session alone: not the steps before the agent's
start, which have a separate limit of 30 minutes, and not the full suite's after step (see [The full
suite](#the-full-suite)). When the limit is reached:

- the runtime is stopped,
- `dev.qory.run.exited` records the limit as the reason,
- `qory run` exits 124, as `timeout(1)` does.

The steps before the agent's start, from the run's open to the join, may take 30 minutes
together: the fetch of the run's repositories, the compose, the install of the runtime, the
copy, the fetch of the run's image, the hooks at session 1's start, the setup commands and the
record of what they changed. No setting changes this limit. When it is reached, the step that
is running stops, the runtime does not start, `dev.qory.run.exited` records `cancelled` with
the reason `timeout`, and `qory run` exits 124 with a line that names the step (see [What `qory run`
does](#what-qory-run-does)). The compose stops at the limit too: qory stops the git command
that fetches a source of the harness. Setup commands that run inside the agent's container, with
`wall.setup: inside`, run in the join, so the session's time limit covers them in place of
this one. The fetch and the build of a run that builds its target's image each have a
separate limit, and do not count in this one: see [The build of the target's
image](#the-build-of-the-targets-image).

A walled write run in a copy can run past the limit: its setup removal has up to 2 minutes, and its git session
up to 5 minutes, plus a minute for each 20,000 files, folders and links in the copy and a minute for each 2 GiB
its files take on disk, at most 60 minutes.

`--timeout 0` lifts the limit `forager.yaml` sets.

A run from a run code takes the time limit of its session only from Qory Apiary, as
`time_limit_minutes` in the run's documents, counted from the agent's start as for any run. When the workflow
declares `before_session`, the limit counts from the first step before the session, and the
session gets what the steps left (see [The steps before the
session](#the-steps-before-the-session)). Each session of a run of several sessions,
session 1 included, takes it from its next-session answer (see [A run of several
sessions](#a-run-of-several-sessions)). Qory Apiary writes it
from the Time limit of the run's workflow on the Workflows page, and writes 180 minutes for
a workflow with no Time limit. Documents with no `time_limit_minutes` give the session no
time limit: qory sets none, and a stack sets none. At the limit the session stops as
any run stops at its limit, and the steps after the agent's exit still run: the full
suite's after step (see [The full suite](#the-full-suite)) and the push step of a write run
(see [The push step of a write run](#the-push-step-of-a-write-run)). `--timeout` stops the
run with exit 2, and `session.run.timeout` does not apply to it (see [The run key from a run
code](#the-run-key-from-a-run-code)).

### The inactivity limit

Set `session.run.inactivity` in `forager.yaml`, such as `90m`, to stop a session that shows
no progress for that long. Without it, a session has no inactivity limit. The limit applies
to every session on the machine, a run from a run code included, and no flag sets it.
`qory config` lists it, or `(none)`.

Progress is any of these:

- a transcript of the session grows, the main one or a subagent's;
- the runtime writes output, or a setup command writes a line;
- a hook's event reaches the run.

Set the limit longer than the longest single shell call of your harness. During one shell
call, such as a test suite that runs for 40 minutes, nothing shows progress, so a shorter
limit stops the session.

When the limit is reached:

- the runtime is stopped, as at the time limit;
- the run closes `failed`, with no reason, or, in a run of several sessions, the
  next-session request says `failed`. The session's exit event in `events.jsonl` keeps how
  the runtime exited, so it says `succeeded` when the runtime exits 0 at the stop signal;
- `qory run` prints `Find what the agent waited for in output.log of the run's record, or
  raise session.run.inactivity in forager.yaml. qory stopped the session because no agent
  made progress for <limit>.` qory names the run's record as the run ends (see [The
  record](#the-record)).

A value of `session.run.inactivity` that is no duration above zero stops `qory run`, exit 2,
before anything starts: `Set session.run.inactivity to a duration above zero, such as 5h30m
or 30s.`, then, for the value `90`, `"90" is not a duration above zero.` qory prints the
value only when it has at most 32 characters, each a digit, `.`, `-`, `+` or a letter of a
unit (`n`, `s`, `u`, `m`, `h`); for any other value the line is `The value is not one.`

In a run of one session, `qory run` prints the line as the run ends, and exits with the
runtime's exit status, or 1 when a signal ended the runtime or it exited 0. In a run of
several sessions, the next-session request says `failed`, and the line comes before the
next session starts, or as the run's last line when no session follows, with the same exit
status (see [A run of several sessions](#a-run-of-several-sessions)).

### How the runtime is stopped

The runtime is stopped at a limit, or when `qory run` gets a signal. Then:

1. The runtime gets the stop signal: `--stop-signal` or `session.run.stop_signal`, else the one
   its descriptor sets, else `SIGTERM`.
2. After the grace time, it gets `SIGKILL`. The grace time is `--stop-grace` or
   `session.run.stop_grace`, 10s unless set. It is the time a session needs to close what it has
   open.

Runtimes differ in what a signal means. One closes its session on `SIGINT` and drops it
on `SIGTERM`. So the signal is yours to choose: `SIGTERM`, `SIGINT`, `SIGHUP`, `SIGQUIT`,
`SIGUSR1` or `SIGUSR2`.

`session.run.timeout`, `session.run.stop_signal` and `session.run.stop_grace` in
`forager.yaml` set these for every run on the machine.

## Limits of each run

`gateway.run_limits` in `forager.yaml` limits each run on the gateway, so that one run
cannot slow down the others. Each run has separate counters.

```yaml
# ~/.config/qory/forager.yaml
gateway:
  run_limits:
    connections: 256          # open at once, 1 to 65536
    requests_per_second: 50   # 1 to 10000
    burst: 200                # requests at once after a pause, 1 to 100000
```

- `connections` is the most connections a run has open through the gateway at once. The
  next one gets `429 Too Many Requests` at once.
- `requests_per_second` is how many requests a run sends a second, and `burst` how many it
  sends at once after a pause. A request past the limit waits up to 5 seconds, then gets
  `429 Too Many Requests`.
- A field you leave out has its default: 256, 50 and 200.
- A value outside its range stops every qory command that reads `forager.yaml`, with the
  fix, such as `Set gateway.run_limits.connections to a number from 1 to 65536, or remove
  it.`, and on the next line `The default is 256.`
- The record has a `dev.qory.run.egress` with the rule `wall:connection-limit` or
  `wall:rate-limit` for a request that gets the `429`, at most one per limit and second.

`qory gateway` applies the same limits to each run it serves. A `qory run` through a
separate gateway gets that gateway's limits.

## Hosts of the stack proxy

`gateway.stack_hosts` in `forager.yaml` lists the hosts that each run's stack proxy
reaches. The stack proxy is a proxy of each run on the gateway, apart from the run's
proxy, and is open until the run's first session starts. A run with a run key or a run code
fetches every git source of its harness through it: the stack, its modules, and the
modules of the checkout's file. A later session of the run fetches nothing.

```yaml
# ~/.config/qory/forager.yaml
gateway:
  stack_hosts: [git.example.com, "*.example.org"]
```

- Each entry is a lower-case host name, an IPv4 address or a `*.` suffix, as in
  `gateway.egress.allow`, with no port, path or scheme. The stack proxy reaches a listed
  host on any port.
- Empty or left out, the stack proxy reaches no host.
- The stack proxy allows a listed host without the run's policy: a listed host that the
  policy denies is allowed too.
- The stack proxy sets no credential of `gateway.credentials` and no credential of the
  run's work. It sets only the run configuration's harness credentials, those with
  `purpose: harness`, on their hosts and paths, and passes the hosts' other paths with
  no credential.
- Behind a wall or through a separate gateway, the stack proxy reaches the gateway's
  machine or a private network address only for a host that `gateway.stack_hosts` lists
  by name and the allow list of the gateway's policy lists by name: `gateway.egress.allow`,
  or for `qory run --policy`, that file's allow list as `gateway.egress` narrows it. A
  `*.` pattern in either list opens no such address. The stack proxy never reaches a
  link-local, multicast, or cloud metadata address.
- The stack proxy counts its connections and requests at the limits of
  `gateway.run_limits`, apart from the run's proxy.
- An entry of another form stops every qory command that reads `forager.yaml`, with the
  fix, such as `Set gateway.stack_hosts[0] to a lower-case host name, an IPv4 address, or
  a *. suffix.`, and on the next line `An entry is a host such as git.example.com, with no
  port, path, or scheme`.
- For each request the stack proxy allows or denies, the gateway prints one line on
  standard error, and the record has a `dev.qory.run.egress` with `channel: stack`.
  When the run configuration sets `harness_hidden`, those records have no `path` and no
  `path_rule`. Of the requests denied at a run limit, the gateway reports at most one a
  second per limit.

`qory gateway` applies the list of its `forager.yaml` to each run it serves. A `qory run`
through a separate gateway gets that gateway's list.

The run configuration that the gateway's server sends can list more hosts, in its
`stack_hosts`, of the same form. The stack proxy passes those hosts as well, for that run
alone, when the gateway's policy allows the host and has no path rule for it. A fetch
through the stack proxy to a host that neither list contains, or that the policy stops,
gets `403`.

## A run's variables

Several sources may set a variable of the agent's process. For each name, the run takes
the value of the highest source that sets it. In a walled run, sources 2 to 4 reach the
agent only under a name that starts with `AGENT_`: see [The agent's variables and the
setup's](#the-agents-variables-and-the-setups).

1. The values qory and the runtime fix: Forager's names, `QORY_HARNESS_HOME`, and the
   variables of the runtime's launch template, such as Codex's `CODEX_HOME`. No
   other source overrides them, `env` in `qory.yaml`, a settings fragment's and a
   module's export included. The `env` of `harness.launch.<runtime>` replaces the
   template's variables, and its values are defaults.
2. The server's run configuration. See [The server](#the-server). Its session secrets,
   secrets with no hosts, reach a walled session's agent and setup under their names,
   with no `AGENT_`.
3. `--env`, the run's.
4. `wall.env`, the machine's.
5. The harness's defaults: `env` in `qory.yaml`, the `env` of
   `harness.launch.<runtime>`, the `env` a settings fragment sets, and what the modules
   export.
6. The shell `qory run` starts in. A walled run takes none of it but the names
   `wall.env` and `--env` list.

Forager's deny list, names such as `PATH` and `DOCKER_HOST`, leaves out a value of
sources 2 to 5, a module's export included.

`--env` and `wall.env` name variables of `qory run`'s environment. `--env` needs no
wall; `--image`, `--mount` and the limits do. A run against the server always has a
wall, since the machine holds an access key: see [An access key needs a
wall](#an-access-key-needs-a-wall).

A value that loses is left out, and the run starts. When a value of `--env` loses, `qory
run` prints a line that says why, with the name as `--env` gives it, such as
`AGENT_LOG_LEVEL`:

```
qory run: AGENT_LOG_LEVEL from --env is not used: apiary.example.com sets it
qory run: PATH from --env is not used: no source may set it
qory run: CLAUDE_CONFIG_DIR from --env is not used: the agent's runtime sets it, so a run never takes it from --env
qory run: LOG_LEVEL from --env is not used: the harness sets it
```

`no source may set it` is for a name on Forager's deny list, `denied-variables.json`.
The runtime's line is for a name on a list of the runtime's, such as `CLAUDE_CONFIG_DIR`
and `ANTHROPIC_MODEL` for Claude Code. For the runtime's model endpoint variable, such as
`AGENT_ANTHROPIC_BASE_URL`, the line says `the run has no model key for its host. Add a
model key for that host in Qory Apiary, or leave AGENT_ANTHROPIC_BASE_URL out`, with
`under gateway.credentials in forager.yaml` in place of `in Qory Apiary` for a run not from Qory
Apiary, or `its value must be an https URL with a host, an optional port and no
user name`. A
value left out for any other reason gets the line without a reason: `qory run:
AGENT_LOG_LEVEL from --env is not used`.

`dev.qory.run.policy_applied` lists every variable by name, never a value: the source
whose value applies, and each value that lost, with its source and why.

### The agent's variables and the setup's

In a walled run, only a variable whose name starts with `AGENT_`, in exact case, reaches
the agent's container. It arrives there with the prefix removed once: `AGENT_MAPS_KEY`
arrives as `MAPS_KEY`, and `AGENT_AGENT_X` as `AGENT_X`. A name in another case, such as
`agent_maps_key`, is an ordinary name.

The rule covers the values of sources 2 to 4: the server's, `--env` and `wall.env`.

- Every other variable of those sources reaches only the setup container, under its name,
  unless Forager's deny list, `denied-variables.json`, lists it: then it reaches no
  container. A program that the setup starts holds these values, and the agent can reach
  that program over the run's network.
- `AGENT_X` reaches the setup container too, as `X`, unless an unprefixed `X` is set, which
  then wins there. Each container has one value per name.
- A setup in the agent's container, with `wall.setup: inside`, gets only the agent's
  variables.
- The values of source 1, Forager's names among them, and the harness's defaults, source
  5, are exempt: they keep their names. So are the server's `QORY_RUN_SYSTEM` and
  `QORY_RUN_REPOSITORIES`.

The rule covers walled runs only. An unwalled run passes each variable under the name it is
given.

When a value of `--env` or `wall.env` does not reach the agent because its name has no
`AGENT_`, `qory run` prints a line once per name for the run, with the name that brings
the value in:

```
qory run: use AGENT_DEPLOY_TARGET in --env: the agent gets only AGENT_ names
qory run: use AGENT_DEPLOY_TARGET in wall.env: the agent gets only AGENT_ names
```

- Every walled run prints the line: with a setup container, with a setup in the agent's
  container (`wall.setup: inside`), and with no setup. With setup commands in the agent's
  container, Forager also prints `Prefix DEPLOY_TARGET with AGENT_ for the setup in the
  agent's container.`
- A long name is shortened in the line, and a line after it gives the full name.
- A name in both `--env` and `wall.env` gets the `--env` line.
- No line is printed when an `AGENT_` name already gives the agent that name, nor for `X`
  when the same source passes both `X` and `AGENT_X`. A value of `AGENT_X` from `--env`
  that is not used gets its line; a value from `wall.env` gets none.
- When the `AGENT_` name would not bring the value in either, a value of `--env` gets the
  line of why it is not used, and a value of `wall.env` gets none:

  ```
  qory run: PATH from --env is not used: no source may set it
  qory run: CLAUDE_CONFIG_DIR from --env is not used: the agent's runtime sets it, so a run never takes it from --env
  qory run: LOG_LEVEL from --env is not used: the harness sets it
  qory run: ANTHROPIC_BASE_URL from --env is not used: the run has no model key for its host. Add a model key for that host in Qory Apiary, or leave ANTHROPIC_BASE_URL out
  qory run: ANTHROPIC_BASE_URL from --env is not used: the run has no model key for its host. Add a model key for that host under gateway.credentials in forager.yaml, or leave ANTHROPIC_BASE_URL out
  qory run: ANTHROPIC_BASE_URL from --env is not used: its value must be an https URL with a host, an optional port and no user name
  ```

  - `no source may set it`: Forager's deny list, `denied-variables.json`, lists the
    name, such as `PATH`. A name whose `AGENT_` form is not a variable's name, such as
    `RUN-DASH`, gets this line too.
  - `the agent's runtime sets it`: a list of the runtime's has the name, such as
    `CLAUDE_CONFIG_DIR` and `ANTHROPIC_MODEL` for Claude Code, or `CODEX_HOME` for Codex.
  - `the harness sets it`: the run fixes the name.
  - The last three lines are for the runtime's model endpoint variable, such as
    `ANTHROPIC_BASE_URL`: its value must be an `https` URL with no user name, a port from
    1 to 65535 if any, and the endpoint host of the run's model key. A run from Qory
    Apiary takes its model keys from Qory Apiary; a run not from Qory Apiary
    takes them from `gateway.credentials` in `forager.yaml`.
  - Another reason gets the line without a reason, such as `qory run: LOG_LEVEL from
    --env is not used`.
- A forge token or a model key of Forager's deny list, such as `GH_TOKEN`, is the
  exception when no setup container gets it: with no setup, or with `wall.setup:
  inside`. Then `qory run` prints, at each session, how to pass it instead:

  ```
  qory run: remove GH_TOKEN from --env: the gateway gives the agent its forge token
    Without a run key, define the token under gateway.credentials in forager.yaml.
  qory run: Remove wall.env[2].
    It is GH_TOKEN, and the gateway gives the agent its forge token.
    Without a run key, define the token under gateway.credentials in forager.yaml.
    wall.env is in ~/.config/qory/forager.yaml.
  ```

  With a setup container, Forager prints the line for it.

The rest of the name after `AGENT_` must be a variable's name: a letter or `_`, then
letters, digits or `_`. The rest is then checked like any name, in any case, as the agent's
container would get it: `AGENT_QORY_X` is checked as `QORY_X`. Before a walled run starts,
qory refuses an `--env` name that the agent's container could not get:

- `remove AGENT_ from --env, or add a name after it, such as AGENT_MAPS_KEY`
- `rename "AGENT_9X" in --env: after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first`,
  with the name quoted, so a control byte in it is printed escaped
- `remove AGENT_PATH from --env: --env never sets PATH in a walled run`, for a rest that is
  Forager's or that Forager's deny list, `denied-variables.json`, lists, such as `HOME`,
  `PATH`, `SSL_CERT_FILE`, a name that ends with `_PROXY`, or a name that starts with
  `QORY_`
- `remove AGENT_GH_TOKEN from --env: the gateway gives the agent its forge token`, then
  `Without a run key, define the token under gateway.credentials in forager.yaml.`, for a
  rest that the deny list lists as a forge token. See [Credentials the agent never
  has](#credentials-the-agent-never-has).
- `remove AGENT_ANTHROPIC_API_KEY from --env: the gateway gives the agent its model key`,
  then `Without a run key, define a model key under gateway.credentials in forager.yaml.`,
  for a rest that the deny list lists as a model key. See [The model key](#the-model-key).

qory refuses such a name in `wall.env` as it reads `forager.yaml`, whatever the wall. The
refusal has the same fix, with `wall.env[<n>]` in place of the name, then a line that
contains the entry as written and the cause, then, for a forge token or a model key, the
`Without a run key` line, then the file:

```
Remove wall.env[1].
  It is AGENT_PATH, and wall.env never sets PATH.
  wall.env is in ~/.config/qory/forager.yaml.
```

## The server

`qory run` starts Forager's gateway on this machine for the run. With a server
configured, the gateway starts by fetching the server's configuration. It signs every
request with the access key's secret, and checks every answer against the server's key
it pins, `apiary_public_key`. The run does not start unless the server answers. Such a
machine holds an access key, so qory needs a wall: see [An access key needs a
wall](#an-access-key-needs-a-wall).

For a node's or node pool's access key, the configuration lists in `workspaces` one id,
`ws_` and 16 characters: the workspace the node or pool belongs to. A configuration
without it is refused, and the run does not start.

The configuration defines where the gateway sends the run's events, and where the run
registers, `run`. A configuration without `run` is refused, and the run does not start.
The gateway registers the run with its labels, the checkout's forge and repository among
them, and the server answers with the run configuration. It fetches it again when the
server reports it changed. It may hold:

- `security_policy`, the server's policy. `gateway.egress` of `forager.yaml` narrows it:
  see [A run's policy file](#a-runs-policy-file). Without it, `gateway.egress` is the
  run's policy.
- `variables`, which reach the agent's process. A value of the server wins over every
  source but the values qory and the runtime fix. See [A run's
  variables](#a-runs-variables).

Behind a separate gateway, the starter, or this machine's qory, registers the run, and the
gateway gets the run configuration.

Once the server accepts the registration, the gateway writes the record's first line,
`dev.qory.run.registered`. It names the run's `workspace`, its `node_id` and its
`instance_id`, the instance id the registration was signed with. This line stays on this
machine: it is never sent to the server.

This line and `dev.qory.run.started` have `forager_version`, the version of Forager that
qory is built with, or `dev` for a build that replaces Forager, and `qory_version`, the
version that `qory version` shows.

`--local` runs with the files alone and the machine's policy. The server is not
contacted. While `access-key-secret`, a key file beside it or `QORY_ACCESS_KEY_SECRET`
holds an access key, qory still needs a wall.

### The access key and the instance

The server knows this machine by its access key, an Ed25519 key. A machine gets its key
in one of two ways: a key generated on the node's page in Qory Apiary, set on the
machine as the `QORY_` variables the page shows, or a key the machine enrols with a
code, with `qory access-key enrol`. See [Enrol with a code](#enrol-with-a-code). The
server keeps only its public key: a key enrolled with a code is made on the machine, and
a key generated on the node's page in Qory Apiary is made in the browser, which shows
its secret once, for you to put on the machine or in a starter's secret store. A key is
never rotated: a new one is enrolled or generated, and the old one revoked.

`gateway.server` of `forager.yaml` holds two values of the key:

- `access_key_id`, the key's id: `ak_` and 16 characters, which the server assigns.
- `apiary_public_key`, the pin: the server's public keys. Every answer of the server is
  verified under one of them. A pin that lists the Forager contract's published fixture
  key is refused.

`QORY_ACCESS_KEY_ID` and `QORY_APIARY_PUBLIC_KEY`, the pin as JSON, hold them when the
file does not. A value set in both is refused.

The key's secret is never in `forager.yaml`. qory reads it from the file descriptor
`--access-key-secret-fd` names, else from `QORY_ACCESS_KEY_SECRET`, else from the file
`access-key-secret` beside `forager.yaml`. The secret is one line: `qak_` and 43
characters. The file is read only when it is a regular file, not a link, that you own
and that grants nothing to the group or to others, in a directory that is yours alone.
The Forager contract's published fixture key is refused.

`--access-key-secret-fd` is a flag of `qory run`, `qory run resend`, `qory run register`,
`qory run end` and `qory gateway`. The descriptor is 3 or above. qory reads it to its end
and closes it first, so nothing it starts inherits it:

```sh
qory run --access-key-secret-fd 3 -- -p "$prompt" 3< "$secret_file"   # with wall in forager.yaml
```

A run against the server without the id or the secret does not start, and `qory run
register` and `qory run end` send nothing. Without a pin, neither does any of them,
`apiary_public_key_missing`.

`QORY_ACCESS_KEY_ID`, `QORY_ACCESS_KEY_SECRET` and `QORY_APIARY_PUBLIC_KEY` stay
Forager's, and so does `QORY_RUN_KEY`, the run key a starter gives a job. Every qory
command reads them into memory when it starts, and removes them from its environment
before it starts anything. So no session, worktree command, tool or integration it starts
inherits them. A `wall.env` or `--env` that names one is refused, and in a walled run so is
one that names it after `AGENT_`, such as `AGENT_QORY_RUN_KEY`. An unwalled agent can
still read the environment qory started with on macOS, and on Linux the starting
environment of the program that started qory, so while `QORY_ACCESS_KEY_SECRET` or
`QORY_RUN_KEY` is set, qory needs a wall: see [An access key needs a
wall](#an-access-key-needs-a-wall) and [The run key](#the-run-key).

`gateway.server.access_key`, `gateway.server.secret` and `QORY_SERVER_SECRET` held a
workspace access key, which servers no longer accept. The two keys are refused, and so is
`QORY_SERVER_SECRET` when `forager.yaml` has `gateway.server`. Remove the two keys from
`forager.yaml` and unset `QORY_SERVER_SECRET` first, since `qory access-key enrol` reads
the file and refuses them too, then connect the machine as a node, with
`qory access-key enrol` or a key generated on the node's page in Qory Apiary. qory
removes `QORY_SERVER_SECRET` from its environment with the three variables, server or
not, and a `wall.env` or `--env` that names it is refused.

Each machine that runs qory is an **instance** of its node. qory names it on every
request:

- Its id is kept in the file `instance-id` beside `forager.yaml`, created by the first
  run with a server. An id that was not made on this machine is replaced. When qory
  cannot write the directory, the id is the process's alone, and qory says so.
- `session.instance.name` is its display name on the server. Unless set, it is the host name, or
  the host name's first label when the whole does not fit: 1 to 64 of `A-Z`, `a-z`,
  `0-9`, dot, underscore and dash, starting with a letter or a digit.

`qory run` prints the node and the instance once the server's configuration is read:
`qory run: node <id>, instance <id>`. When the server refuses, qory says what the
refusal means and what to do, then Forager's words and the code:

| Code | What it means |
| --- | --- |
| `unauthorized` | the server refused the request: it does not know the access key, has revoked it, or this machine's clock is more than five minutes off; check the clock, else move this machine to a new key with `qory access-key enrol --replace`; for a key from `QORY_ACCESS_KEY_SECRET` or `--access-key-secret-fd`, enrol a new key |
| `answer_unsigned` | an answer does not verify under the pin |
| `instance_limit` | the node's live instances are at its limit |
| `node_uses_gateway` | the machine's node goes through a gateway, and `gateway.server.via` is not set: set it, or set the node to "Direct" in Qory Apiary. See [A machine with a separate access key, behind a gateway](#a-machine-with-a-separate-access-key-behind-a-gateway) |

A gateway's access key runs no sessions. When the server's configuration names a gateway's
node, `qory run` stops before the run registers:

```text
✗ this machine's gateway serves other machines and runs no sessions; give this machine a separate node
```

#### Enrol with a code

An owner or administrator in Qory Apiary creates an enrolment code on the node's page.
The code is used once, and lasts 15 minutes.

```sh
qory access-key enrol https://apiary.example qecn_…
```

qory makes the key, keeps its secret in `access-key-secret.new`, mode `0600`, and prints
its fingerprint. It sends the server the public key, named `session.instance.name`, else
the host name; when the host name does not fit a name, set `session.instance.name`. The key is
active as soon as the server answers.

The server's answer is signed. qory moves the secret to `access-key-secret`, then
writes `gateway.server.access_key_id` into `forager.yaml`, and `gateway.server.url` and the
pin, `gateway.server.apiary_public_key`, when the file has none. A file without a
`gateway` section gains one at its end. A pin already there is kept. The rest of the
file, its comments and its order stay as they are.

qory keeps the verified answer, with the request it answers, in `enrolment-answer`
beside `forager.yaml`, mode `0600`, until the enrolment is finished. Should enrol stop
after the answer came, the same command finishes the enrolment on this machine from
that file, at any time, without asking the server again, which refuses a used code.

Before it makes a key, qory checks the code against the pin `forager.yaml` has, so a code
of another server is refused. When `forager.yaml` names another `gateway.server.url`,
enrol refuses: enrol with that server, or change `gateway.server.url` first.

When `access-key-secret` exists, enrol stops with an error, so it never replaces this
machine's access key unasked: use `--replace`, below, to move the machine to a new key,
or `--print` for a key kept elsewhere. The one exception is a retry: the same command,
with the same code, within the 15 minutes, while `access-key-secret` still holds the key
made for it, retries with that key.

When the enrolment does not complete:

| Answer | What qory does |
| --- | --- |
| 401, `unauthorized` | the code was used or has expired. The secret made for it, in `access-key-secret.new`, is moved aside, and enrolling needs a new code. If you did not use the code, someone else did: tell the owner or administrator in Qory Apiary who made it. They must revoke the key the code enrolled |
| `key_invalid` | the server refused the key. The secret made for it, in `access-key-secret.new`, is moved aside, and enrolling needs a new code |
| `key_limit` | the node already holds two keys. qory keeps the key: once an owner or administrator in Qory Apiary has revoked one of them, the same command within the 15 minutes succeeds |
| 429, `rate_limited`, signed | this code was tried too often. `forager.yaml` is not changed. qory keeps the key, and the same command, run later within the code's 15 minutes, retries with it. An unsigned 429 is an `answer_unsigned` |
| `answer_unsigned`, or no answer | the answer does not verify under the server's key the code names, or never came. `forager.yaml` is not changed. qory keeps the key, and the same command within the 15 minutes retries with it |

A secret enrol moves aside goes to `access-key-secret.old.<Unix time>`. It is deleted
once a new key is enrolled and a run uses it. Enrol moves aside only
`access-key-secret.new`: a refused enrolment never moves or changes
`access-key-secret`. A key the server enrolled for something else is deleted from
`access-key-secret.new` instead, since it is active until it is revoked in Qory Apiary.

Enrol refuses while `QORY_ACCESS_KEY_ID`, `QORY_ACCESS_KEY_SECRET` or
`QORY_APIARY_PUBLIC_KEY` is set: the key it keeps in this machine's files would
contradict the variable. Unset it, or use `--print`. It also refuses while a run without
a wall is running on this machine: it must end before a key is made.

#### Replace the machine's access key

```sh
qory access-key enrol --replace https://apiary.example qecn_…
```

`--replace` moves a machine that holds a key to a new one, with a new code. The old key
stays in use until the new one is active. qory makes the new key in
`access-key-secret.new`, mode `0600`, and enrols it; `access-key-secret` and
`forager.yaml` stay as they are until the server's signed answer, so an enrolment that
does not complete leaves the old key working, and the table above says what to do. Then
the new secret takes the place of `access-key-secret`, `forager.yaml` names the new key,
and the old secret is removed. qory names the old key: it still works on Qory Apiary
until an owner or administrator revokes it on the node's page, unless it is revoked
already.

The enrolment uses the code alone, never the old key, so a key the server has revoked
can be replaced too. Before the server's answer, the same command within the code's 15
minutes retries with the new key; after it, the same command finishes the replacement
on this machine, at any time. On a machine without a key,
`--replace` enrols as the command does without it. `--replace` and `--print` do not go
together.

Should `enrolment-answer` be lost or damaged after a replacement stopped between the new
secret taking the place of `access-key-secret` and `forager.yaml` naming the new key, the
old key's secret is still in `access-key-secret.replaced` beside `forager.yaml`, which
still names the old key's id: move it back to `access-key-secret` to restore the
machine, unless the old key was revoked, and revoke the new key on the node's page in
Qory Apiary, since it is active on the server.

#### When `enrolment-answer` is refused

`enrolment-answer` holds no secret: the enrolment request, with the new key's public
key, and the server's signed answer to it. qory refuses one that does not verify for the
command's server, code and key, and one that is not an answer at all stops every enrol
without `--print`. Removing it is safe: it loses no secret, only the way to finish the
enrolment without the server, which refuses the code it used. Once it is removed, what
to do depends on what the directory holds:

- `access-key-secret.new` is still there: the server enrolled the new key, and nothing
  was put in place, so the machine still holds its old key, if it had one. Revoke the
  new key, the one enrol named in `enrolled as …`, on the node's page in Qory Apiary,
  then enrol with a new code, with `--replace` when the machine holds a key; enrol moves
  the unused new key aside.
- `access-key-secret.new` is gone, and `forager.yaml` does not name the new key: the new
  key is in `access-key-secret`, beside another key's id or none. Revoke the new key on
  the node's page in Qory Apiary. After a replacement, move `access-key-secret.replaced`
  back as the paragraph above says; otherwise enrol again with a new code and
  `--replace`.
- `forager.yaml` names the new key: the enrolment is done, and nothing needs running.
  After a replacement, revoke the old key on the node's page in Qory Apiary, unless it
  is revoked already, and delete `access-key-secret.replaced` if it is still there: it
  holds the old key's secret.

#### For a starter

A starter is a CI, or any system that starts jobs on runners. It keeps a node pool's access
key in its secret store, and the runners keep none.

With `--print`, enrol writes no key and no setting on this machine. It prints
the settings on stdout, one `NAME=value` line each, and everything else on stderr.

`qory access-key enrol --print <server> <code>` prints three lines:

```sh
QORY_ACCESS_KEY_ID=ak_0123456789abcdef
QORY_ACCESS_KEY_SECRET=qak_…
QORY_APIARY_PUBLIC_KEY=[{"alg":"ed25519","public_key":"mptNqtgGKgLhLZxmOGfpBQkdeBNH7QN3Qs9ETNumy8Q"}]
```

A key generated on the node's page in Qory Apiary comes as the same three variables.

Only `QORY_ACCESS_KEY_SECRET` belongs in the starter's secret store. The id and the pin are
plain settings; `QORY_APIARY_PUBLIC_KEY` is the pin as JSON. The starter's `forager.yaml`
then needs `gateway.server.url` alone, and `gateway.server.via` when it reaches Qory Apiary
only through the gateway. Such a starter enrols through the gateway too, with `--via`: see
[A machine with a separate access key, behind a gateway](#a-machine-with-a-separate-access-key-behind-a-gateway).

For each job, the starter registers the run, and the run key goes to the job:

```sh
run_key="$(qory run register --run-key-fd 3 --run-id "$run_id" --label issue=77 --title "Fix the parser" 3>&1)"
```

`qory run register` registers the run with the pool's key and writes the run key to the
descriptor `--run-key-fd` names, 3 here, which `3>&1` hands to the command substitution.
stdout gets nothing, and every other line goes to stderr:

```text
qory run register: node np_f1xt0re000000000, instance 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d
qory run register: run 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d, through the gateway gateway.example:8443, to start by 2026-10-11T12:10:00Z
The run key goes to the job as a secret: whoever holds it can act for this run until the run ends. Nothing was written on this machine.
```

Give the job the run key as a secret. Capture it, never echo it: a CI masks only the values
it was told are secret, so register it as masked where the CI can.

Use a new run id for each attempt, a retry included; without `--run-id`, qory makes one,
and the second line names it. `--instance-id` names the runner the run takes a place on:
by default the run's id, for a runner used once. `--attach-within` is how long the
runner has to start the run, in whole seconds, such as `15m`; by default the server's
window, and never more than the server allows.

The labels and what the run is about go to `qory run register`: `--label`, `--kind`,
`--title`, `--subject` and `--details`. With a run key, `qory run` refuses them, and adds
no `forge` or `repository` of the checkout's: give them as labels.

On the runner, `qory run` given the run key goes through the gateway the run key names. The
runner holds no access key, and its `forager.yaml` names no server and no gateway. The job
hands qory the run key on a descriptor, here stdin:

```sh
printf %s "$run_key" | qory run --run-key-fd 0 -- -p "$prompt"
```

Keep the run key in a shell variable, as here, rather than export `QORY_RUN_KEY`:
`--run-key-fd` together with an exported `QORY_RUN_KEY` is refused.

A job step that holds the run key in its environment exposes it to an unwalled agent: the
agent runs as you, and can read that environment, whatever the variable is called. Behind a
gateway, run the agent with a wall. See [The run key](#the-run-key).

When the job is done, or to stop it: `qory run end "$run_id" --outcome failed --reason
checks_failed`. Without `--outcome`, the run is cancelled, with no outcome given. A run has
one outcome. See [How a run ends there](#how-a-run-ends-there).

`qory run register` refuses before it registers, exit 2: a `forager.yaml` without a server,
`forager.yaml defines no server to register the run with`; no `--run-key-fd`, `qory run
register writes the run key to a descriptor, and --run-key-fd names none: name one of 3 or
above, such as --run-key-fd 3`; a descriptor below 3, or one that is not open; and a
gateway's access key, once the server's configuration names a gateway's node: `this access
key is a gateway's, and a gateway registers no runs: register with the key of the node pool
the run belongs to`. When the server refuses the registration, qory says what the refusal
means and what to do, then Forager's words and the code:

| Code | What it means |
| --- | --- |
| `no_default_gateway` | the key's node is set to "Default gateway", and no default gateway serves its workspace: mark a gateway as default in Qory Apiary, or choose one for the node |
| `gateway_not_serving` | the gateway the key's node names no longer serves the node's workspace: choose another gateway for the node in Qory Apiary |
| `gateway_without_key` | the gateway the key's node goes through has no active access key, so no run could start there: enrol a key for the gateway, then register again |
| `node_is_direct` | the key's node is set to "Direct": each of its machines registers each run itself, and a starter registers none. Choose a gateway for the node in Qory Apiary |
| `gateway_key` | the access key is a gateway's, and a gateway registers no runs: register with the key of the node pool the run belongs to |
| `instance_limit` | the node's live instances have reached its limit, so the run is not registered: wait for a run to end, or have an owner or administrator in Qory Apiary clear an instance |
| `run_id_used` | the run id is already used by another run: leave out `--run-id`, or give a new one |

A run key that cannot be written once the run registered is said as `the run <run-id> is
registered, and its run key could not be written to --run-key-fd <n>: <err>; end the run
with qory run end <run-id>`.

The key is for the starter, so `enrol --print` leaves the server and the pin of this
machine's `forager.yaml` aside: it checks the code against `QORY_APIARY_PUBLIC_KEY`
when that is set. The key's name is still this machine's, and the key is active as soon
as the server answers. It keeps nothing, so an enrolment whose answer is lost or does
not verify cannot be retried: get a new code, and have the owner or administrator in
Qory Apiary revoke the key qory printed the fingerprint of, should Qory Apiary show it.

#### Stored secrets

Stored secrets reach only a run that signs with this machine's access key. On a machine
that holds that key, qory starts no run without a wall: see [An access key needs a
wall](#an-access-key-needs-a-wall).

#### An access key needs a wall

On a machine that holds an access key, qory needs a wall. An unwalled run is refused before
it starts, `key_needs_wall`, whether the key comes from `access-key-secret` or a key file beside
it, from `QORY_ACCESS_KEY_SECRET`, and, against the server, from `--access-key-secret-fd` too.
`--local` and a `forager.yaml` without a server are included, except for a key given by
`--access-key-secret-fd` alone. To run agents without a wall, keep the key with a starter and
run the machine behind a gateway: see [For a starter](#for-a-starter).

The refusal says where the key is:

```text
/home/you/.config/qory/access-key-secret holds this machine's access key, so qory needs a wall: --wall docker, or wall in forager.yaml; or keep the key with a starter, and run this machine without it, behind a gateway (key_needs_wall)
```

It begins `QORY_ACCESS_KEY_SECRET holds an access key` for the variable, and
`--access-key-secret-fd gives an access key` for the descriptor. A key file beside
`access-key-secret` is `access-key-secret.new`, `access-key-secret.replaced`, or a secret
enrol moved aside, `access-key-secret.old.<Unix time>`: an unwalled agent could read each,
and the refusal names the one it found.

`QORY_ACCESS_KEY_SECRET` refuses an unwalled `--local` run too, though the run contacts no
server: on macOS the agent can read the environment qory started with, and on Linux the
starting environment of the program that started qory. A key given by
`--access-key-secret-fd` alone does not: qory reads the descriptor and closes it before
anything starts, so an unwalled run that contacts no server, `--local` or one whose
`forager.yaml` has no server, may have it. An unwalled run against the server with that key
is refused.

### A checkout's labels

The server chooses a run's policy by the run's labels. qory takes two of them from the
checkout's origin remote, `forge` and `repository`, and an agent can change the remote by
rewriting `.git/config`. So qory keeps the two labels the origin remote gives at the
checkout's first run the server accepts, directly or through `gateway.server.via`. They
are kept in `labels/` beside `forager.yaml`, mode 0700, one file per checkout, mode 0600,
named by the SHA-256 of the checkout's real path. A run the server refuses keeps nothing.
An agent without a wall runs as you and can rewrite `labels/` too, so the labels hold for
walled runs.

A later run whose origin remote gives other labels does not start. It is refused before
anything starts or registers, `labels_changed`, exit 2, and no event is written:

```text
the checkout /home/you/src/app first ran against the server as forge git.example.com, repository acme/app, and its origin remote now gives forge git.example.com, repository acme/shop; the server chooses a run's policy by its labels, so the run does not start: if you changed the remote, run the same command with --relabel (labels_changed)
```

A checkout without an origin remote reads `no forge, no repository`. If you changed the
remote, run the same command with `--relabel`: the run starts, and once the server
accepts it, qory keeps the new labels and says so:

```text
qory run: the checkout's labels are now forge git.example.com, repository acme/shop
```

A label given with `--label` is used as given: it is neither checked nor kept. A run
with `--local`, a run without a server and a run given a run key neither check nor keep
labels: behind a gateway its run key names, the run's starter chose its labels.
`--relabel` is refused with `--local` and with a run key. When the labels cannot be
kept, qory says so in one line, and the run goes on.

## Through a separate gateway

A run goes through a separate gateway when it is given a run key, by `--run-key-fd`,
`QORY_RUN_KEY` or a run code that `--run-code-file` redeems, or when `forager.yaml` sets
`gateway.server.via` on a machine with a separate access key. qory then starts no gateway
itself. The run key names the gateway; no setting does.

The gateway is `qory gateway` on another machine, or a service on this one: see [the
gateway as a service](gateway.md). The session reaches it over TLS 1.3, at the address the
run key names, and every request carries the run key. The proxy, the policy, the
credentials and the access key are the gateway's, on its machine, and the gateway reports
the run to Qory Apiary. Without a run key or `gateway.server.via`, nothing changes: `qory
run` starts a gateway itself for each run.

The run's first line names the gateway and the run:

```text
qory run: through the gateway gateway.example:8443, run 0192…
```

### The run key

A run's starter gets the run key from Qory Apiary with `qory run register`, and gives it to
the job: see [For a starter](#for-a-starter). It names the run and the gateway. `qory run`
takes it from the descriptor `--run-key-fd` names, or from `QORY_RUN_KEY`, or redeems a run
code for it ([The run key from a run code](#the-run-key-from-a-run-code)):

- `--run-key-fd <n>`: 0 for stdin, or a descriptor of 3 or above. qory reads it to its end
  and closes it before anything starts, so nothing it starts inherits it. With 0, the
  agent's stdin is empty.
- `QORY_RUN_KEY`: qory takes it out of its environment when it starts, as it does the access
  key's variables, so no program it starts receives it. `--env` and `wall.env` refuse it,
  and `AGENT_QORY_RUN_KEY` too. Only a walled run takes it.

Giving it both ways is refused: `--run-key-fd and QORY_RUN_KEY both give a run key; give it
one way`. White space around the key is left out.

An unwalled agent behind a gateway holds at most the run key. qory takes `QORY_RUN_KEY` out
of the environment the agent gets. On Linux, an agent that runs as you without
`CAP_SYS_PTRACE` reads neither qory's environment nor its memory: qory is not dumpable. But
it can read, through `/proc`, the environment that the program that started qory started
with, such as a job step's shell, and that environment may contain `QORY_RUN_KEY`. The agent
can also read the environment of any other process of yours that started with
`QORY_RUN_KEY` set. On macOS, an agent that runs as you can read the environment qory
started with. Within the live run, whoever holds the run key can post events and open proxy
connections as the session, for that run only. A wall keeps it out.

So an unwalled run with `QORY_RUN_KEY` set is refused before anything starts:

```text
QORY_RUN_KEY is in the environment qory started with, which an unwalled agent can read (on macOS always, on Linux through the program that started qory), so qory needs a wall: --wall docker, or wall in forager.yaml; or give the run key with --run-key-fd, such as --run-key-fd 0 for stdin (run_key_needs_wall)
```

`--run-key-fd` keeps the run key out of qory's environment, not out of the job's: see [For a
starter](#for-a-starter). Behind a gateway, run the agent with a wall.

The run key never appears in qory's output. A value that is not a run key is refused, exit
2, naming the part that is wrong and never the value: `QORY_RUN_KEY is not a run key:
<reason>`, or `--run-key-fd <n> gives no run key: <reason>`.

The run's id is the run key's. A `--run-id` that differs is refused, in Forager's words:
`the run id <id> is not the one QORY_RUN_KEY names, <key's id>`.

The run's labels and what it is about are its registration's, which its starter made:
`--label`, `--kind`, `--title`, `--subject` and `--details` are refused, such as `--kind and
--title go into the run's registration, and a run key is given, by QORY_RUN_KEY,
--run-key-fd or --run-code-file: its starter registered the run already, so give them to
qory run register`.
qory sends no `forge` or `repository` of the checkout's either: the starter gives them as
labels.

A run given a run key starts Claude Code with `--setting-sources user`,
`--strict-mcp-config` and `--mcp-config` with the harness's MCP list, or an empty one when
the harness has none: Claude Code reads no settings of the checkout's `.claude` and no
`.mcp.json`, and loads no MCP server but those `--mcp-config` names. Other runtimes get
none of these flags. For any runtime, a run given a run key reads no `git` or `env` key
and no machine harness setting, such as `launch` or `home`, from the checkout's `qory.yaml`:
your `qory.yaml` and the files above the checkout set those. Without a wall, Claude Code
reads the settings, `CLAUDE.md`, plugins and memory of the user running qory, as
`--setting-sources user` reads them. Behind a wall, Claude Code starts on an empty
configuration folder, as on every walled run of Claude Code: see [Claude Code behind a
wall](#claude-code-behind-a-wall). A run through `gateway.server.via` goes through the
gateway that its run key names, and keeps the checkout rules of a run you start yourself:
it gets none of these flags, and qory reads the checkout's `qory.yaml` as for a run
without a run key.

These checks guard against what the run's image and the repository's files leave in place: a
configuration folder, managed settings or variables that change what Claude Code does. A
harness home inside the folder the run runs in, where the repository decides what is
there, stops every walled run and every run with a run key before the compose, see [What `qory run`
does](#what-qory-run-does).
They do not hold against a repository that acts against
them. The image's programs, and the commands the repository's configuration runs, run as the
agent's user in the agent's container, so they can change what Claude Code reads after qory
checked it, such as through a program they leave running. Against a hostile repository, the
boundary is the wall: the container reaches out only through the gateway, the credentials
stay at the gateway, outside the container, and the gateway starts the tools `gateway.tools`
defines, outside the container too; Claude Code's shell and edit tools run inside it. The
run's record is written outside the container, and what Forager and the gateway record, the
run's start and end and its egress, cannot be changed from inside it. The hook events come
from inside the container, so a program left running there can send hook events Claude Code
did not make.

### The run key from a run code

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
the run installs its runtime from them, see The runtime's program. One newline after the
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
[Secret values in qory's lines](#secret-values-in-qorys-lines) describes: the lines that
start with `✓`, `✗` or `⚠` and their continuations; every `qory run:` line, Forager's
lines among them; and the last error line, an error of the flags included. Each of these
lines goes there only when qory prints it on stderr too. The output of the programs that
qory starts, the agent and git among them, does not go there. As it starts, before it opens any
file, every qory command removes `QORY_STATUS_FD` from its environment and marks the
descriptor close-on-exec, so no program that it starts receives either. A value that is not a number, is 0, 1 or 2, or is not an
open descriptor gets one line on stderr from `qory run`, which then writes its lines to
stderr only. After a write to the descriptor fails, qory prints one line on stderr and
writes nothing more there; the run goes on. The descriptor works on Linux and macOS only.

#### What the run takes from the response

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
ends, see [The full suite](#the-full-suite). With `shared_run` true, the run has more than
one session, see [A run of several sessions](#a-run-of-several-sessions). With `base_held`
true, qory merges no base before the first session, see [The merge of the
base](#the-merge-of-the-base). With `unfinished_held` true, qory pushes no unfinished work, see
[The push step of a write run](#the-push-step-of-a-write-run). `session_access` lowers the first session alone, see [Read
workflows](#read-workflows). qory checks no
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
  folder](#qorys-temporary-folder)), which qory removes when the run ends. Behind a wall, `in/` is mounted
  read-only at the same path. The file has the inputs' members, with each hidden character
  in their text written as `<U+XXXX>` (see [Hidden characters](#hidden-characters)), then one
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
  when it sets none (see [The full suite](#the-full-suite)). `fetch` is the `fetch` commands
  of the composed modules, in compose order, or `[]` when no module declares one; the
  harness runs them at the start of the session, and qory in the full suite. `install` is the
  `commands.install` line of the same file. The harness runs it in the agent's container once
  per session, before its first check; any install line works, a plain `pip install -r
  requirements.txt` included. `install` is `""` when the file sets none. `outbox` is the
  absolute path of the session's outbox as the session sees it, left out for a run with no
  outbox. Beside `inputs.json`, qory writes `outputs.json`, mode 0600: the outputs of the
  work item's stage, or `[]` for none and for a run with no run API (see [The outputs of a
  session](#the-outputs-of-a-session)).
  `start_commits` has, for each repository of the run's branch that the run may push,
  `{"path": <the repository's folder, absolute, as the session sees it>, "commit": <the
  commit the session starts at>}`, and for each read target `{"path": …, "commit": <the commit the run fetched>,
  "read_only": true}`, which the push and its checks skip; it is `[]` for a run with no
  branch. A run whose documents list `change_requests` also has `change_requests`, one entry
  per change request (see [Work on a person's change
  request](#work-on-a-persons-change-request)). A session of a workflow with steps before it also has `step_results`, the folder
  of their results (see [The steps before the
  session](#the-steps-before-the-session)), and so has the review session after it in a
  run at `write-no-push` (see [A review after Verify](#a-review-after-verify)). A later
  session whose workflow's start hooks ran at session 1 has `start_hooks`, one entry per hook:
  `{"workflow": "verify-implementation", "point": "before-matrix", "hook": "matrix.sh", "state":
  "red", "file": "start-hooks/0.json"}`, with `state` `green` or `red`. `file` is the hook's
  record, relative to the folder of that `inputs.json`: qory writes the folder `start-hooks`
  beside each `inputs.json` that lists it, in `in/` and in the home (see [Hooks between
  sessions](#hooks-between-sessions)). A session after an enrich hook that wrote notes has
  `hook_notes`, one entry per notes file: `{"point": "after-implementation", "hook":
  "context.sh", "file": "hook-notes/1-0.md"}`, with the folder `hook-notes` beside the
  `inputs.json` (see [The notes of enrich hooks](#the-notes-of-enrich-hooks)). The session
  of an agent hook also has `hook_session` (see [Agent hooks](#agent-hooks)).
  `start_artifacts` is the folder of the session's launch snapshot, `<in>/start-artifacts`
  (see [The scope check before the push](#the-scope-check-before-the-push)).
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
  [Qory's images](#qorys-images)).
  `key_shapes` is `key-shapes.json`, the file in the composed home with the key shapes that
  `mask.shapes` of `forager.yaml` adds; it is absent when the file adds none (see [Key shapes
  and credential names](#key-shapes-and-credential-names)). `process`, `trigger` and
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
  into a fault file (see [A fault file of the harness](#a-fault-file-of-the-harness)). A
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
  milliseconds (see [The inactivity limit](#the-inactivity-limit)), and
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
  submit program (see [The submit program](#the-submit-program)) and the run has an outbox,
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
  (see [Read workflows](#read-workflows)), qory compares it with `deliver` of the artifact types of the first module of the composed
  harness, in stack order, that has a `process.yaml`. In the compose step, qory prints one
  line for each type whose `send` differs, in the documents' order and then the harness's,
  with the type cut to 19 characters: `qory run: deliver: pull-request at end_of_run from the
  documents; harness has after_gate`, `qory run: deliver: pull-request at end_of_run from
  the documents; harness has none`, or `qory run: deliver: no pull-request from the
  documents; harness has after_gate`. A run whose level is not `write` prints no such
  line;
- takes its time limit as [Time limits](#time-limits) says.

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
`write-no-push`, `write`, and `session_access` can lower it further. See [Read workflows](#read-workflows). In a run of several sessions
that writes, one session can have `read` and the others can write (see [A reading session in a
run that writes](#a-reading-session-in-a-run-that-writes)).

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
check](#the-head-check)). When no version of the run confirms a commit that the run pushed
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
head check](#the-head-check).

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
run](#the-push-step-of-a-write-run).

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
  [The wall](#the-wall)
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
  workflows](#read-workflows)
- `The workflow <workflow> only reads the checkout and wall.setup is inside, so the run
  did not start`, after the compose, for a read run with `wall.setup: inside`, which
  closes the run with the reason `read_needs_setup_outside`; it ends with `so the session
  did not start` before a later session that only reads
- `Allow Docker for the image <image>, or remove docker: true from the workflow
  <workflow> (image_without_docker)`, at the join, for a session whose workflow sets
  `docker: true` on an image with no Docker; a run from a run code ends it with `; the
  code is used`; see [Nested Docker](#nested-docker)
- `The setup container of this run was not removed, so the session did not start`,
  after the setup, for a read run whose setup container was not removed, which closes the
  run with the reason `read_needs_setup_removed`; see [Read workflows](#read-workflows)
- `add a skill workflow-<workflow> to <harness>, or set another runtime in Qory Apiary:
  codex runs no command by its name from a headless start, and the composed harness has
  no skill workflow-<workflow> or <workflow>; the code is used`, after the compose, for
  a workflow that is only a command on `codex`
- `The run's host proxy, through which qory fetches the run's repositories, did not open:
  <error>; the code is used`, without `; the code is used` for a run given a run key

#### The build of the target's image

A run whose documents have `build` builds its target's image first, and then works in
that image. The build runs once per run, before session 1. Later sessions and reviews use
the built image.

1. The run opens in the image that `wall.prebuild_image` names: an entry of
   `wall.images` with `docker: true` and a runtime such as `sysbox-runc`. `wall.image`
   stays the run's default image, and the push checks run in it. The machine also needs
   `wall.user`, `wall.images_allow` covering `build.image_destination`, and, when
   `pool.registry` is set, both places of `build` under it. A run with no wall stops
   with `set wall.adapter to docker in forager.yaml, with no --wall none: a run that
   builds its target's image runs behind a wall; the code is used`, and one whose
   `wall.images_allow` does not cover the place with `add <image_destination> to
   wall.images_allow in forager.yaml: a run that builds its target's image starts in the
   image it pushes there; the code is used`. Both close the run `failed` with
   `machine_setup_invalid` before any container starts.
2. The run stops before the build when its policy selects another image, with `ask Qory
   Apiary's instance admin: the run's policy selects the image <image>, and a run that
   builds its target's image starts in wall.prebuild_image; the code is used` and the
   reason `machine_setup_invalid`. It also stops when its policy is not the one of the
   server's run configuration, with `build: set a run configuration for the run's
   workspace in Qory Apiary: the build runs under its policy alone, and the run's policy
   is <source>; the code is used` and the reason `machine_setup_invalid`.
3. The fetch step fetches the head of the target's default branch, after the run's
   repositories, into a separate folder: `pool/runs/<run id>` in qory's state
   directory, outside the working folder. The step's log says `fetching <repository> at
   its default branch's head to build the environment image` first. A run that fetches
   none of its repositories still has the fetch step, for this fetch alone.

   qory then reads the environment_ref of the fetched commit: the git object id of the
   folder `.devcontainer`, or, when `.devcontainer` is not a folder, of the file
   `.devcontainer.json`. When it is not `build.environment_ref`, someone changed the
   configuration after Qory Apiary read it, and the step's log says `no action needed:
   the target's development container configuration changed after Qory Apiary read it,
   so this build shares no environment image with other builds`. The build then makes
   the target image from the fetched commit alone: it pushes nothing to
   `build.environment_destination` and does not start from `build.environment_image`.
   `dev.qory.run.built` then has no environment image, and such a run never ends with
   `environment_image_missing`. The build prints neither `build: kept the environment
   image as …` nor `build: kept no separate environment image, …`.

   The build also shares no environment image when the image is built from a file
   outside the folder or file that the environment_ref is the id of. For the folder
   `.devcontainer`, `devcontainer.json`, the Dockerfile, the build context and every
   local feature must be in `.devcontainer/`. For the file `.devcontainer.json`, the
   configuration must use `image`, with no Dockerfile and no local feature. The step's
   log then says `keep devcontainer.json, its Dockerfile, build context and local
   features in .devcontainer/ to share the environment image with other builds: this
   build reads files outside .devcontainer/, so it shares none`, and the build goes on
   as above.

   The files on disk after the checkout must also be that folder or file byte for byte. A
   `.gitattributes` rule that changes their line ends or encoding, a submodule or an empty
   folder in `.devcontainer`, a link in it that is absolute, that does not resolve, or
   that leaves it at any step as the system follows it, even to come back (a link may pass
   through the repository's root and back in, as `../.devcontainer/x` does), and two names
   that differ only in case on a disk that ignores case, as on macOS, each stop the
   sharing. The step's log then says `remove the .gitattributes rules, submodules and
   outward links that change .devcontainer/ or .devcontainer.json on checkout to share the
   environment image with other builds: the checked-out files differ from the commit, so
   this build shares none`, and the build goes on as above.

   When `build.environment_ref` is not a git object id, the target is not a git
   repository qory can check, so the build shares no environment image, with no line.

   When git cannot read the environment_ref of the fetched commit, the run closes
   `failed` with `target_fetch_failed` and `The read of the environment definition in the
   fetched repository failed: git ls-tree: <cause>; the code is used`.
4. After the compose, Forager's `build join` step runs `qory run prebuild-step` behind
   the wall, in that folder. The build gets none of the run's variables: none of the
   server's, of `--env` or of `wall.env`. It gets the proxy, without its password, and
   `QORY_RUN_ID`.
5. qory checks the build's result, writes `dev.qory.run.built`, and switches the run to
   the built image, `<build.image_destination>@<digest>`. While the gateway does not
   answer, or answers that it may take the switch later, such as with 503, qory sends the
   same image again, waiting longer each time, for up to 2 minutes. A switch still refused
   ends the run `failed` with `build_platform_failed` and `The run built its image, and
   could not start in that image; the code is used`. When a container of the run may still
   run after the failed switch, the line is `The run built its image, and could not start
   in that image. A container of the run may still run; the code is used`. Ask the
   instance admin to remove that container. A switch to an image outside
   `wall.images_allow` ends it with `machine_setup_invalid` and the line of step 1.
6. The run then goes on as any run, in the built image: the image's fetch, the hooks, the
   setup and the sessions.

**What the instance admin installs.** A machine that runs builds needs:

- Linux, with Docker Engine 28 or later and a runtime for nested Docker, as [Nested
  Docker](#nested-docker) describes;
- Qory's `prebuild` image, or an image built FROM it, as [Qory's images](#qorys-images)
  shows, defined in `wall.images` and set in `wall.prebuild_image` as step 1 describes;
- a CA bundle at `/etc/ssl/certs/ca-certificates.crt`, or at another path that [TLS on
  credential hosts](#tls-on-credential-hosts) lists, when the run has an authority made
  for it.

The fetch for the build runs on the machine through the run's host proxy, which does not
start without that CA bundle. The run then closes `failed` with `target_fetch_failed` and
stops with `The run's host proxy, through which qory fetches the run's repositories, did not
open: install a CA bundle at …`.

The fetch for the build may take 15 minutes and the build 30 minutes. Neither counts in
the 30 minutes of the steps before the agent's start. The build's session, with the push
of its images, may take 40 minutes. Past its limit, the run ends `cancelled` with the
reason `timeout` and exits 124, with `the run was cancelled during the fetch of the
target's default branch for the build:` or `the run was cancelled during the build of
the environment image:`, then the limit it ran past: `the fetch for the build may take
at most 15 minutes; the code is used`, `the build may take at most 30 minutes; the code
is used`, or, for the build's session, `the build and its push may take at most 40
minutes; the code is used`.

A build that fails ends the run `failed`, with its line and a reason that says which
side failed: the repository's configuration, or Qory.

| Reason | Side | When |
|---|---|---|
| `build_config_missing` | repository | The target has no development container configuration at its default branch's head, such as no `.devcontainer/devcontainer.json`. |
| `build_config_refused` | repository | The configuration asks for what the build does not take, such as `dockerComposeFile`, neither `image` nor `build`, features that ask for access to the host, a `RUN` keyword split over two lines, or a `build.cacheFrom` entry that starts with `-`. |
| `build_commands_failed` | repository | What the configuration runs failed: a `RUN` step of its Dockerfile or features, `onCreateCommand` or `updateContentCommand`, a `COPY` of a file the repository does not have, or a pull of a base image or feature it names that its registry does not have or denies. |
| `prebuilt_image_too_large` | repository | The image is larger than the run allows. |
| `build_platform_failed` | Qory | Qory's side of the build failed, such as the push of the images, the gateway refusing or not answering the build join or the switch, a `wall.prebuild_image` without buildx, a pull that did not reach its registry, was rate limited or failed on TLS, or a denied pull of a standard image, `<pool.registry>/shared/<name>`. A failure qory cannot place gets this reason too. |
| `environment_image_missing` | Qory | The environment image is not in its registry. A pull of it that fails for another reason, or a refusal of it, is `build_platform_failed`. |

The build writes its cause to its result. qory takes only the causes it knows from the
result, which is written where the repository's code runs, and ends any other with
`build_platform_failed`. It takes `environment_image_missing` only for a run with
`build.environment_image`, and `prebuilt_image_too_large` only for a run with
`build.largest_prebuilt_image_bytes`; otherwise those also end with
`build_platform_failed`.

When the build of the images, its start, or the read of its result fails, the line
starts with `build: `. A failed push of the images, or a
failed read of their digests or size from the registry, prints its line with no `build: `,
such as `check docker push's lines behind the wall, and that the run's egress reaches the
registry: docker push exited 1`. When the build wrote no error to its result, the
line after it, `the build's last line: <line>`, quotes the last line the build wrote.
qory reads the result only when it is a regular file of at most 1 MiB. A build join
the gateway returned an error for ends the run `failed` with `build_platform_failed`
and `build: The gateway returned an error for the start of the build: <error>`; one that
got no response, with `build: The start of the build got no response from the gateway, so
qory cannot tell whether the build ran`; one whose gateway did not prove the key that the
run key names, with `build: ask Qory Apiary's instance admin to check the run's gateway:
<cause>, so qory cannot tell whether the build ran`. A run stopped during the fetch or the
build ends as any run stopped before its session. A run that Qory Apiary closes during the
build, or ends before the build join or the switch, ends as one it closes during a
session, with Qory Apiary's reason and `and the build was stopped`. The build's lines go
to stderr and the step's log as the build wrote them, with no `qory run: ` before them,
and never to the status descriptor.

The build fetches the target's repository from the host of the run's repositories,
`QORY_RUN_SYSTEM`. A fetch for the build that fails ends the run `failed` with
`target_fetch_failed` and the fetch's line. When the target has no address on that host,
the fetch step stops the run before the build. The run closes `failed` with
`build_platform_failed`, and qory exits 1 with these lines, then `qory run: the record is
in <record>`:

```text
qory run: build: The run's target is not a repository, so the build did not start
  The target has no address on <host>, the host of the run's repositories, and the build builds a repository.
```

With no `QORY_RUN_SYSTEM`, line 2 is `The run has no host for its repositories, and the
build builds a repository.`, indented by two spaces as well.

**The build's two steps.** `qory run prebuild-step` builds the development container
configuration of the fetched repository on the wall's nested Docker, in two steps:

1. The environment step builds the environment image from the configuration. The build
   keeps this image apart, tagged `<build.environment_destination>:<run id>`, and
   pushes it, only when the image depends on the configuration alone: no
   Dockerfile, build context or local feature outside `.devcontainer/`, and no
   `${localEnv:…}`, `${env:…}`, `${localWorkspaceFolder…}` or `${devcontainerId}` in
   `image`, `build` or `features`. Otherwise it prints `build: kept no separate
   environment image, since <reason>; the target image contains the whole build`, but
   not when the fetch step found that the build shares no environment image, as step 3
   of [The build of the target's image](#the-build-of-the-targets-image) says. When
   the documents set `build.environment_image`, the build skips this step and pulls that
   image, with `build: pulled the environment image <image> in <seconds>s; the
   environment step is skipped`.
2. The target step builds the target image from the environment image, tagged
   `<build.image_destination>:<run id>`. It adds the Docker engine, Chromium, ffmpeg and
   the parsers, as **The tools step** in this section describes, and makes the wall
   user, `wall.user` in `forager.yaml`, the image's user. Then it copies the repository to `/workspace` and
   runs the configuration's commands there, as the wall user.

The `docker build` steps get the run's proxy as Docker's predefined build arguments,
`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `ALL_PROXY` and `FTP_PROXY`, which the image does
not keep. The configuration's commands get the proxy, and the run's authorities as
`ca.pem` when the run has them, from a folder bound read-only at `/qory/proxy`, never from
the container's environment. So `ssh`, `git://`, anything over UDP, and a pull from a
registry outside the run's egress fail in the build. The same folder gives the commands
the variables the harness's modules export, as a session gets them, such as a package
manager's store; the proxy's and the configuration's values win.

**The run's certificates in each step.** Behind the wall, the run's proxy ends TLS for
each host that the run holds a credential for, such as the host of the run's
repositories, with a certificate of the run's authority. So each `RUN` step of the build
gets the run's bundle of authorities, for that step only:

- The bundle is a secret mount at `/run/qory/ca.pem`, which every user of the step can
  read, and `SSL_CERT_FILE`, `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`,
  `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `AWS_CA_BUNDLE` and the variables that
  `wall.ca_env` and `wall.ca_trust` list are set to that path. curl, git, Node, Python's
  `requests` and the other programs that read these variables trust the run's
  certificates.
- Every `RUN` of the Dockerfile gets them, in every stage, `ONBUILD RUN` included, and so
  do the features' install scripts and the tools step. qory runs `devcontainer build`
  with a `docker` program that qory provides, which adds the mounts to a copy of the
  Dockerfile that `devcontainer build` writes, in a folder of the build, and removes the
  copy after the build. The repository's files do not change. The `ONBUILD` triggers
  that come with a base image, from the build that made it, run without the mounts.
- The bundle contains the authorities of the base image, then the run's. The base image
  is the image of `image`, or the image that the Dockerfile's `build.target` stage
  starts from, or its last stage when `build.target` is not set. So a step trusts what
  the base image trusts, as it does without the wall, and the hosts that the proxy
  answers for. qory reads the base image's authorities from the first of
  `/etc/ssl/certs/ca-certificates.crt`, `/etc/pki/tls/certs/ca-bundle.crt`,
  `/etc/ssl/ca-bundle.pem` and `/etc/ssl/cert.pem` that has one, as the wall does for the
  agent's container.
- Every stage gets the same bundle. A stage that starts from another image trusts the
  base image's authorities, not that image's: a fetch from a host whose certificate only
  that image trusts fails.
- When the base image is not known before the build, such as `FROM scratch` or a name
  with a build argument, or it has no authority at those paths, the bundle is the run's
  bundle: the `prebuild` image's authorities and the run's. A base image that the engine
  does not have before the build, such as one pinned by digest, qory pulls first, as the
  build pulls it, and shows `build: pulled the base image <image> in <seconds>`. When
  that pull fails, or qory cannot read the base image, the bundle is the run's bundle
  too, and the build's log shows `build: RUN steps trust the run's bundle, not the
  authorities of <image>, which qory could not read: <reason>`, where the reason is the
  last line of the failed `docker` command.
- BuildKit takes a secret of at most 500 KiB. When the base image's authorities and the
  run's are larger, the bundle is the run's bundle, and the reason in that line is `its
  authorities and the run's are larger than 500 KiB, the most a build secret can be`.
- An authority that a `RUN` step or a feature adds to the image is not in the bundle, so
  a later step that sets one of the five variables does not trust it.
- Nothing stays in the image: a secret mount is in no layer, and the variables are in
  neither the image's environment nor its history. An image may set the five variables
  to files in the image. The build stops on an image whose environment sets one of them
  to a path under `/run/qory/`, which an `ENV` line that reads the `ARG` lines below
  writes, with `build: remove the ENV lines that set <names> to a path under /run/qory/:
  that folder exists only during a RUN step; the image is removed`.
- Programs that read only the system's store of certificates, or a separate store, do
  not trust the run's certificates: `apt-get` over `https`, Debian's `wget`, which uses
  GnuTLS, and Java's `cacerts`, with Maven and Gradle. Nor do commands that clear the
  environment, such as `env -i`, `su -` and `sudo` with its default `env_reset`. On a
  host that the proxy ends TLS for, these fail with a certificate error.
- The mounts change each `RUN` step's cache key once: a cache of a build without them,
  such as one that `build.cacheFrom` names, does not match, and the next build's cache
  does. The bundle's content is not in the key.

A Dockerfile that pins its frontend with a syntax line, such as `# syntax=docker/dockerfile:1.4`,
or with `build.args.BUILDKIT_SYNTAX`, needs a `docker/dockerfile` with secret mounts,
which BuildKit added in 1.2. Before 1.10, where BuildKit added `env=` on a secret mount,
the frontend cannot set a variable from a secret, so each stage
gets the five variables as `ARG` lines set to `/run/qory/ca.pem`: `docker history`
shows that path, never the bundle. Before 1.2, the build stops before it builds, with
`build: raise the syntax line of .devcontainer/Dockerfile to docker/dockerfile:1 or later:
the build gives each RUN step the run's certificates through a secret mount, which
docker/dockerfile:1.1 does not have`, or, for the build argument, `build: raise
build.args.BUILDKIT_SYNTAX in .devcontainer/devcontainer.json to docker/dockerfile:1 or
later: …`. A Dockerfile with no syntax line builds with the frontend of the wall's Docker
Engine.

When qory cannot give each `RUN` step the mounts, the build stops before any step runs,
with one of these lines:

- `build: keep RUN keywords on one line and heredocs as <<NAME: qory could not mount the
  run's certificates`, when a `RUN` keyword is split across a continued line, such as
  `RU\` then `N` on the next line, or a here-document ends with a word other than
  letters, digits, `_`, `.` and `-`, such as `<<EOF;` or `<<-` with no word, since qory
  cannot then tell which lines are instructions.
- `build: install Docker's buildx plugin in the prebuild image: qory gives certificates
  only to buildx builds`, when `devcontainer build` runs another build, such as `docker
  build` when the `prebuild` image has no buildx plugin.
- `build: check that qory and devcontainer build share TMPDIR: buildx did not get one
  Dockerfile under it`, when `docker buildx build` gets no Dockerfile, more than one, a
  file that is not in the folder `TMPDIR` names, or `/tmp` when it is not set, or an
  option without its value.
- `build: check the folder TMPDIR is set to: qory could not read the Dockerfile
  devcontainer build wrote: <reason>`, such as `it is larger than 16 MiB`.
- `build: check the build's temporary folder: qory could not write the Dockerfile with
  the run's certificates: <reason>`.

A `build.cacheFrom` entry, or a field of one, that starts with `-` stops every build,
with or without the wall, since `docker buildx build` can read it as an option:
`build: start each build.cacheFrom entry with an image or type=registry, not with -, in
.devcontainer/devcontainer.json`.

A build without the run's bundle, `/qory/ca-bundle.pem`, adds no mount.

The build pulls each image and each feature of the development container configuration
from its registry: Docker Hub for a name with no host, such as `debian:12`. Add the hosts
of each of those registries to each allow list that is under `enforce`: the
`security_policy` of the workspace's run configuration in Qory Apiary, and
`gateway.egress.allow` in the gateway's `forager.yaml` (see [A run's policy
file](#a-runs-policy-file)). A pull from these registries needs these hosts:

- Docker Hub: `registry-1.docker.io`, `auth.docker.io` and
  `production.cloudfront.docker.com`;
- GitHub's registry, which serves the features under `ghcr.io/devcontainers/features`:
  `ghcr.io` and `pkg-containers.githubusercontent.com`;
- Microsoft's registry: `mcr.microsoft.com` and `*.data.mcr.microsoft.com`;
- Quay: `quay.io` and `*.quay.io`.

Allowing a registry's hosts lets every run of the workspace reach that registry and upload
to it, the agent's sessions of the run that builds included. Docker Hub, GitHub's registry
and Quay accept uploads from anyone with an account. So allow only the registries that
your builds read from.

The helper then pushes the environment image, when the build kept one apart, then the
target image, with `docker push` through the run's proxy and a docker configuration that
has no login. It writes what it pushed, or why it did not, to `out/result.json`. From the
result, qory writes `dev.qory.run.built` with the target image by digest, its size in the
registry, the commit the build fetched, and `build.environment_ref`. The event has the
environment image by digest when the build pushed one or started from
`build.environment_image`. It has the configuration's base image by digest when the build
resolved it, and none when the build started from `build.environment_image`, or when the
Dockerfile starts `FROM scratch` or from an image whose name or platform is known only
during the build. The build's last line is `build: built <image> in <seconds>s: <size>`,
with the size such as `4.1 GiB (4400000000 bytes)`.

**The tools step.** The target step adds tools to the image it starts from, whether
the configuration builds that image or names a prebuilt one, such as
`mcr.microsoft.com/devcontainers/base`. The run's sessions find them without a download.

Before it adds them, the step upgrades the packages of that image from the package sources
that the image has. It removes no package, and keeps the version of each package that the
image holds or pins, and each configuration file that was changed. A source that the build
cannot reach, or whose signature is not valid, is skipped; on Alpine 3.17, it stops the
build. When no source is left, the build stops, and its log has `Check that the build can
reach the package sources of the base image.`

The step adds:

- The Docker engine, so a session under the nested Docker daemon that Forager starts can
  run `docker compose up`: `dockerd`, `containerd`, `containerd-shim-runc-v2`, `runc`,
  `docker-init`, `docker-proxy` and `docker` in `/usr/local/bin`, from Docker's static
  release 29.10.2 from `https://download.docker.com/linux/static/stable/`, and the Compose
  plugin 5.8.1 from the `docker/compose` release on GitHub at
  `/usr/local/lib/docker/cli-plugins/docker-compose`. The step checks the sha256 sum of
  each download, which is in `internal/prebuild/tools.go` and equals the one in
  `images/agent-docker/Dockerfile`, before it installs the file. The base image's package
  manager installs `iptables`, which brings `ip6tables`, with the base image's libraries.
  The step adds no `docker` group and no `/etc/docker/daemon.json`.
- Chromium at `/usr/bin/chromium`, and `ffmpeg` with `ffprobe`, with Noto's fonts for
  Latin and other scripts, CJK, and color emoji. Where Chromium comes from depends on the
  base image:
  - **Debian**, any release: `apt-get` installs the `chromium` package.
  - **Ubuntu 22.04 and 24.04**, `amd64` and `arm64`: Ubuntu's `chromium` package is a
    snap, which does not run in a container, so the step downloads Chrome for Testing
    161.0.8219.4, the Chromium of Playwright 1.66.1 (browser revision 1260), from
    `https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/`. `curl`
    allows `https` only and follows no redirect. The step checks the archive's sha256
    sum, which is in `internal/prebuild/tools.go`, before it extracts the archive to
    `/opt/qory/chromium`, owned by root, and links `/usr/bin/chromium` to it. It installs
    the libraries that Playwright's `install-deps` lists for the release, `curl`, and
    `unzip` with `apt-get`. A base that has a file at `/usr/bin/chromium` stops the step,
    and the build's log has `Remove /usr/bin/chromium from the base image: the build links
    it to Chromium in /opt/qory/chromium`.
  - **Alpine**, any release, `x86_64` and `aarch64`: `apk` installs the `chromium`
    package.

  `apt-get` installs `ffmpeg`, the fonts and the libraries with no recommended packages
  from the apt sources that the base image has, and removes its archives and lists in the
  same layer; `apk` installs them from the base image's apk repositories and does the same.
  Their versions are the ones the base image's suite serves on the day of the
  build, so they differ between builds.
- The Node parsers and the grammars in `/opt/qory/parsers`, as in the `agent` image (see
  [Qory's images](#qorys-images)): a copy of the folder of the same path in the `prebuild`
  image.
  The folder belongs to root and is read-only for every other user.
- `node`, when the base image has none on its `PATH`: on Debian and Ubuntu, a copy of the
  `prebuild` image's `/usr/local/bin/node`, Node 24; on Alpine, the `nodejs` package,
  linked at `/usr/local/bin/node`. An image that has `node` keeps it, and gets
  `/usr/local/bin/node` as a link to it when nothing is there. The parsers need Node 20.19
  or later. When the `nodejs` package is older, the build's log has `use a base image
  whose nodejs package is node 20.19 or later: it installs node <version>`.

Then the step checks, as the wall user, that Chromium starts, `ffmpeg`, `ffprobe` and
`node` run, `dockerd --version`, `docker --version` and `docker compose version` (with
`DOCKER_CONFIG` unset) run, each parser loads at the version of `package.json`, each
grammar loads and parses a comment, and the wall user cannot write to
`/opt/qory/parsers`. The build's log prints the versions of Chromium, ffmpeg, ffprobe,
dockerd, docker, Compose, node and each parser, and the names of the grammars. A failed
check prints its fix first in the build's log, and the run stops with `build: read the
build log for the failed step, adding Docker, Chromium, ffmpeg and the parsers`, then the
last line that `docker build` wrote to stderr. Behind the wall, `apt-get` or `apk`
reaches the base image's package sources, and `curl` reaches `download.docker.com`,
`github.com` and `release-assets.githubusercontent.com`, where the Compose release
redirects, and, on Ubuntu, `storage.googleapis.com`, through the run's proxy, so the
run's egress must include them.
`storage.googleapis.com` is the one host of the Chromium download.

Before it builds a layer, the step reads `ID` and `VERSION_ID` of `/etc/os-release`, the
architecture, and whether `apt-get`, `apk` and `node` are on the `PATH`, in a container of
the base image with no network. It stops when the base is not Debian, Ubuntu 22.04 or
24.04 for `amd64` or `arm64`, or Alpine, or lacks its package manager, `apt-get` or `apk`.
The line after `build: ` is the fix, and the next line has the image's value in quotes, at
most 32 characters of it, or `empty`:

- `use Debian, Ubuntu 22.04, Ubuntu 24.04 or Alpine: the build adds Chromium only to
  these`, then `this image's ID is "<ID>"`, or `this image's VERSION_ID is
  "<VERSION_ID>"` for an Ubuntu release that is not listed;
- `use Ubuntu 24.04 for amd64 or arm64: the build adds Chromium only for these`, then
  `this image's architecture is "<architecture>"`, and the same for Ubuntu 22.04;
- `use Debian with apt-get: the build installs ffmpeg and fonts with it`, with no next
  line, and the same for each base with its package manager, such as `use Alpine with
  apk`;
- `use a base image with sh and /etc/os-release: the build could not read its system`,
  then the last line that the container wrote to stderr, when the container fails.

A Fedora base, or an Ubuntu base of another release, stops the build this way. A
`prebuild` image that is not built FROM the `agent` image stops the build with `build the
image of wall.prebuild_image FROM Qory's agent image, which has the parsers`, then `the
folder /opt/qory/parsers has none`. When neither the base image nor the `prebuild` image
has `node`, the build stops with `use a base image with node, or build the image of
wall.prebuild_image FROM Qory's agent image`, then `there is no node program at
/usr/local/bin/node`.

The step adds about 1.6 GiB to the image, measured on
`mcr.microsoft.com/devcontainers/base` for arm64 (1.3 GiB before, 3.0 GiB after), and
about 1.4 GiB on `mcr.microsoft.com/devcontainers/typescript-node` (2.7 GiB before, 4.1
GiB after). Those sizes are from before the step added the Docker engine, whose size is not
measured, and upgraded the image's packages. The upgrade added 0.4 to 0.6 GB to Debian and
Ubuntu images that were 6 to 14 months old, and 9 MB to an Alpine image.

**The size limit.** The build keeps an image of any size, unless the documents' `build`
has `largest_prebuilt_image_bytes`: an integer of 1 or more, in decimal bytes, as Docker
shows sizes (10 GB is `10000000000`). With the member, the build reads the size of the
repository's image with `docker image inspect`. The repository's image is the image of
the environment step, or the image of `build.environment_image`, before the tools step:
the limit does not count what qory adds. On
`mcr.microsoft.com/devcontainers/typescript-node`, a repository image of 2.7 GiB (2.9 GB)
is under a limit of `3000000000`, and is kept although the final image is 4.1 GiB.

When the size is greater than the limit, the build stops before the tools step, and
pushes nothing. It removes an image it built, and leaves the image of
`build.environment_image`. The run closes `failed` with the reason
`prebuilt_image_too_large`, and qory exits 1 with these lines:

```text
qory run: build: The repository's image is over the limit for an environment image.
  The image is 5.0 GB (5000000001 bytes), before qory adds Docker, Chromium, ffmpeg and the parsers.
  The limit is 5.0 GB (5000000000 bytes). The image is removed.
```

The last line has no `The image is removed.` when the build started from
`build.environment_image`. A repository image of exactly the limit is kept. Documents
that set the member to anything but an integer from 1 to 9223372036854775807, `null`
included, stop the run with `it breaks documents.schema.json`: see [What the run takes
from the response](#what-the-run-takes-from-the-response).

#### The run's harness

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
proxy](#hosts-of-the-stack-proxy)). So list the host of each of those repositories in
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
fetched, as [What `qory run` does](#what-qory-run-does) describes.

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

#### A hidden harness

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

#### A run of several sessions

A run whose documents set `shared_run` to `true` runs one session after another on its
checkout and its branch, until Qory Apiary ends it. After each session, once the suite's
result is posted and the push step passed, qory sends the next-session request over the
gateway's link: the session's number, the state the session ended in, and its reason. qory
sends no request after a session that ended `paused`, that a stop ended, that did not join,
or whose push step failed or found the run ended; the run closes as that session ended. When
qory returns the work item for a check or a demo that failed before session 1, it sends the
request for session 1 with no session (see [The steps before the
session](#the-steps-before-the-session)). A new session can follow a Codex session that
ended `paused`, see [A Codex session that stops for its model
key](#a-codex-session-that-stops-for-its-model-key).

An agent hook at a session's end runs as a session too, and takes the next number (see
[Agent hooks](#agent-hooks)). qory sends no next-session request for it. So with one agent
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
(see [Read workflows](#read-workflows)). qory does not read a member of the answer that `next-session-answer.schema.json` does not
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
   version](#a-pinned-version)), else the newest, with [npm's
   signature](#npms-signature) checked (see [The runtime's program](#the-runtimes-program));
3. writes the session's inputs, and, for Codex, gives the session a new Codex home and
   removes the home of the session before, with its files;
4. joins the session with the answer's model key and time limit, counted from the agent's
   start. The route to qory serves the session that runs (see [The route to
   qory](#the-route-to-qory)). Each session's agent gets its number in `QORY_SESSION`,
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
  run](#the-push-step-of-a-write-run)), and closes the run as the session ended.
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
  writes](#a-reading-session-in-a-run-that-writes)) and a review join (see [A review session in
  a run that writes](#a-review-session-in-a-run-that-writes)), or a step before the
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
session](#the-outputs-of-a-session)). An output that no session wrote again is not stored
again. The members that `pushed-commits` marks list every commit of the run except the
base's commits that a merge of the base brought in, since the run's start commit is set once,
at session 1. When no session of the run pushed to the target, they list the branch's
commits past the run's target version and past each base version that the run merged, see
[The outputs of a session](#the-outputs-of-a-session). The commits that earlier sessions
pushed stay on the branch.

##### A Codex session that stops for its model key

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
copy](#a-run-that-may-write-works-in-a-copy). When the run ends before the new session
starts, as when a stop comes between the two sessions, nothing comes back: the copy stays,
and qory prints where it is. A setup container that qory cannot remove before the new session
closes the run `failed`, and qory prints the removal's error.

The run closes `paused` when a session stops on a key that stopped a session of the run
before, or when the run's record has no model key for the session, or when the run's time
limit has passed. A run without a wall, and a run that gets no run configuration from Qory
Apiary, such as one with `--local`, close `paused` after the first such session. A run of
Claude Code starts no new session: the gateway sends a refused request again with another key
within the session.

#### The merge of the base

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
  step of a write run](#the-push-step-of-a-write-run), the commit and its checks, are then a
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
push](#the-scope-check-before-the-push)) skips the base's commits, and measures each other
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

#### The verdict of a session that does not judge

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

#### A push that sets a member that qory fills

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

### Work on a person's change request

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
plan (see [The scope check before the push](#the-scope-check-before-the-push)) and pushes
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
session](#the-steps-before-the-session).

### The push step of a write run

A write run of a work item ends with a push step: qory commits what the agent left, pushes
it to the branch `<write_place.ref>`, and stores a version of each output that the
session wrote (see [The outputs of a session](#the-outputs-of-a-session)). The next run
of the work item starts at the newest commit that a run
pushed and a person did not cancel, when that commit descends from the commit of its start
version. See [What the run takes from the response](#what-the-run-takes-from-the-response). The step runs after each session of the run, once the agent exited, and before the
next session or the run's close. A setup container is gone by then: qory removes it before the step, in the wall step `remove the setup
container`, so no process in it writes the working folder after the check. Its kind is `push` and its name is `push <write_place.ref> to <system>/<path>`. In a run that merges the base, a step of kind `commit` and a step
of kind `merge` come first, see [The merge of the base](#the-merge-of-the-base). A walled run
that runs the full suite or a hook after the session has the step of kind `commit` too, and
runs them between items 4 and 5 below, so on the commit that it pushes, unless a person pushes to the branch of a change request while
they run (see [Work on a person's change request](#work-on-a-persons-change-request)). A read target of the documents is fetched and not pushed: the step
checks, commits and pushes no read target, and the version it stores has no entry of one.
When the agent made commits in a read target, the step prints, once in the run and before
the push of the target, which goes on:

```text
qory run: The commits in a read-only repository were not kept: a run changes only its target.
  The repository is <path>.
```

`<path>` is the read target's path on its host, such as `acme/lib`. A read target whose
`.git` does not pass the check of a further repository gets no line.
A write run with no branch, such as a run
with no repository, gets the step to store its outputs alone, with the name `store the
outputs`: it pushes nothing, and opens no push proxy and no host proxy.

The step runs when its documents set `access` to `write`, `workflows` of the stack declares
the workflow's access as `write`, an agent session ran, however it ended, and the run works
on the branch of its work item or read its work item through the run API. A workflow that
the stack does not declare counts as `read`.
A session that failed, timed out, was cancelled or ended `paused` gets the same step and
the same checks as one that succeeded, and stores no output. The commit keeps its subject
and gets the body line `The run ended <state>: <reason>.` `<reason>` is `exit <code>` for
a session with no reason. A session that succeeded has no such line, except after a fault:
see [A fault file of the harness](#a-fault-file-of-the-harness).

With `unfinished_held` true in the documents, qory pushes no unfinished work: neither what the
agent left nor the commits since the last push. That is so after a session that did not
succeed, with a fault file, with a suite that cannot run, when a check refuses a commit, and
when the merge of the base fails. The step prints `qory run: The work is not finished, so qory
did not push it.` It is a step of kind `push` with the name `Not pushed: the run did not
finish`, or the commit step when the check refuses a commit. When a later session of the run succeeds, its push has the work.

A run has no step in these cases, and what the agent left stays in the working folder only:

- A read run.
- A `write-no-push` run. When its documents have `access: write`, qory still pushes a merge
  of the base before the first session (see [The merge of the
  base](#the-merge-of-the-base)).
- A run whose session did not start, or stopped with an error of the session itself.
- A run that Qory Apiary ended during its session. What the agent left stays on the machine
  and is deleted with it, so nothing reaches the branch.
- A run on a machine that is lost: nothing is left to run the step.

When the session left a fault file in the outbox, the step pushes and then fails with the
fault: see [A fault file of the harness](#a-fault-file-of-the-harness).

The step does this, in order, for the target, the one repository it pushes. The step leaves
each read target's checkout as the agent left it: no check, commit or push.

1. qory checks the target again, because the agent could write to its `.git`. The
   check stops on a key in a configuration file in `.git` that neither `git init` nor the
   fetch writes, apart from `user.name` and `user.email` in `.git/config`, which the commit
   of this step does not use, on such a file that is not a regular file, on `alternates`, on
   `info/grafts`, on a `commondir` file, on a `.git` with no `HEAD`, `objects` or `refs`,
   on a link in `.git`, and on a hard link in `.git` outside `objects`.
2. qory removes `.git/index.lock` of the target, a file that an agent killed in a git
   command leaves behind, and prints `qory run: removed .git/index.lock of <path>, which the
   agent left when it stopped`. qory does this only for a walled run, whose container the
   session removed: when it could not, the run's push proxy does not open, and the step
   runs no git. With an agent on the host, the stop of the agent is not proven, and a lock
   fails the step. qory removes only that file, and only as a regular file in a `.git`
   directory, so a link stops the check and any other lock stays.
3. qory commits what the agent left in the target, with the message `Changes left by
   run <run number>` and the author and committer `qory <qory@localhost>`. A new file is in
   the commit unless git ignores it through `.gitignore` or `.git/info/exclude`. The commit
   has a file or a link that took the place of a folder, and a folder that took the place of
   a file. `.qory` and the links into it stay out, also when the agent staged them. When a
   commit of the agent has them, a gitlink in `.qory` too, qory's commit puts them back as they were at the start of
   the run, and the file stays in the working folder. A repository inside a repository stays
   out, as its files and as a gitlink, and qory prints `have the agent leave plain files in
   <folder> of <path> to push them: that folder is a repository, so qory left it out of the
   commit, and what it has stays in the working folder`, once for each folder. On a disk that
   ignores case, a folder that the branch and the working folder spell in two letter cases
   can get one line for each spelling. A folder with a `.git` entry
   counts as such a repository also when git does not read it as one, such as a `.git` file
   with no `gitdir:` line or an empty `.git` folder; the commit has what `HEAD` has at the
   folder's path. A link to a repository is no such folder: the commit has the link, and qory
   reads nothing through it. A link that took the place of the folder of a gitlink stays out
   with no line: the commit keeps the gitlink. A path that the setup changed stays out while it is as the setup left it:
   after a setup outside the agent's container, qory records each changed path and its
   content, and commits a path only if the agent changed it again. With
   `wall.setup: inside`, the setup runs in the agent's container, so what it changed counts
   as what the agent left. No hook in `.git` runs. The git of the commit runs with
   `core.filemode` and `core.symlinks` on and `core.precomposeunicode` off, whatever
   `.git/config` sets, as the restore of a hook's changes does, so the commit has a change of
   a file's mode. It sets `core.ignorecase` as the disk needs it, whatever `.git/config` sets:
   on a disk that tells letter cases apart, the commit has a file renamed in letter case alone
   by its new name; on a disk that ignores case, such as macOS's, it keeps the file by its
   name in the branch, so the push carries no rename in letter case alone. A failed commit
   pushes nothing.
4. qory checks each commit from the start commit to `HEAD`, merges included. A commit that
   has a path under `.qory/outbox/`, in any letter case such as `.QORY/Outbox/`, as `git add
   -f` makes one, stops the step before the push, and the run closes `failed`. qory prints
   `qory run: Keep .qory/outbox/ out of the commits of this run; qory pushed nothing.`, then
   four lines indented by two spaces: `A commit of this run has a path under
   .qory/outbox/.`, `Repository <system>/<path>.`, `Commit <commit>.` and `Path <path>.` A
   commit that added the path and a later commit that removed it counts too, since the push
   would send the file in the history. A list of the commits that fails stops the step
   before any push: `qory run: Start the run again: the list of the run's commits failed.`,
   then `Listing the commits of <path> from commit <start> to <head> failed: <error>. qory
   pushed nothing. The run code is used up.` indented by two spaces. When `HEAD` is past the
   session's start, qory then checks the commits for keys, see [The check for keys before
   the push](#the-check-for-keys-before-the-push), and their scope, see [The scope check
   before the push](#the-scope-check-before-the-push), on a fresh clone: a failure stops the
   step before the push, except that the commits before a refused one are pushed. After a
   session that succeeded, qory then reads, fills and checks the session's outputs with the
   heads that the push would leave, see [The outputs of a
   session](#the-outputs-of-a-session): an output that fails stops the step before any push,
   and the run closes `failed` with the end code `outputs_invalid`.
   With the full suite or a hook after the session, the step of kind `commit` ends here, and
   the step of kind `push` starts after them: qory checks the target as in item 1 again, and
   pushes the commit that `HEAD` had before them, whatever `HEAD` names by then. What they
   leave in the working folder is in no commit, now or after a later session, until an agent
   changes it. A key or scope check that refuses a commit runs neither: the commits before the
   refused one are pushed in the step of kind `commit`, and the run ends.
5. When `HEAD` is past the commit the run expected, qory checks the head of the branch on the
   forge: see [The head check](#the-head-check). A failure stops the step before the push.
6. qory pushes the target to `refs/heads/<write_place.ref>`, through the run's push proxy:
   a fast-forward push, or a push with a lease where the head check requires one. It prints
   `qory run: pushed <write_place.ref> to <path> at <commit>`, where `<commit>` is the
   commit's first 12 characters. With no new commit, it prints `qory run: no new commits to
   push`, and pushes nothing.
   After the push and its [report](#the-report-of-a-push), qory closes the read proxy
   before the store of step 7.
7. After a session that succeeded, qory stores a version of each output of the outbox, see
   [The outputs of a session](#the-outputs-of-a-session). After a 429, qory waits for
   `Retry-After`, at most 60 seconds, and sends the request again, at most 5 requests in
   all. After a request with no answer, or with a status of 500 or above, qory reads the
   work item's artifacts first, and sends the request again only when no version of this
   run has the same files, by name and SHA-256 sum.

The push proxy is the run's second proxy on the run's gateway. qory starts it for the push,
after it removed the setup container, and closes it when the push returns. It sets only the
run configuration's push credentials, on the hosts and paths of their items, and returns
403 to every other host and path. The run's policy does not apply there. The run's gateway
returns 403 to a push that is not a plain push to the refs of the push credential, its
`push_refs`: the run's branch, the branch of each change request that the run works on, and
the branches that qory pushes to when it cannot merge a change request's branch:
`<write_place.ref>` when the working folder is a change request, and
`<write_place.ref>-<name>` for each other folder (see [Work on a person's change
request](#work-on-a-persons-change-request)). A push to any other ref, a signed push, and a
push with push options get 403. qory pushes each folder to its branch alone.

A run whose run configuration has no push credential has no push proxy. The step fails with
`qory run: This run has no push credential, so qory pushed nothing.`, then `  The run
configuration has no credential with purpose push.`, and qory pushes nothing. The run closes
`failed` with the reason `push_credential_missing`. A credential in forager.yaml is never a
push credential. The run's proxy, which the agent, the setup, the fetch, and the runtime's
install go through, sets no push credential, so a push through it gets 403, as a credential
with no `push_refs` does.

The step counts toward the run's time limit, and has 120 seconds when the run has less left,
also after the session used up the limit. The 120 seconds do not count the full suite's after
step, which ends before the push step starts. A run can pass its time limit by up to 120
seconds. A first signal, before or during the step, cuts the step to at most 15 seconds. A
second signal ends the step at once. A step that one of these ended has the state
`cancelled`, and the commits it made stay in the working folder.

The run closes as its last session ended, whatever the step did:

- A session that timed out closes `cancelled` with the reason `timeout`, exit 124.
- A session that stopped because the model provider rejected a model key closes
  `paused` with the reason `model_key_switch` and the runtime's exit status, when a model
  key of the run is usable, or when no model key is usable, none is at its limit
  and a rejected key waits for its renewal.
- Any other session that stopped for the run's model keys closes `paused` with the
  reason `model_key_limit` and the runtime's exit status. With no usable key, the reason
  is `model_key_limit` when a key is at its limit, also while another key waits for its
  renewal.
- A Codex session that stopped for its model key does not close the run when a new
  session follows it (see [A Codex session that stops for its model
  key](#a-codex-session-that-stops-for-its-model-key)). The run closes as the last session
  ended.
- A session that failed because the model provider rejected every model key of the run
  closes `failed` with the reason `model_key_unauthorized` and the runtime's exit status.
- Any other session that failed closes `failed`.

A fault file of the harness changes this close, see [A fault file of the
harness](#a-fault-file-of-the-harness).

The line of a failed step is printed after the run's end. After a session that succeeded,
the step sets the close:

- A failed step closes the run `failed`, exit 1.
- A step stopped at the time limit closes the run `cancelled` with the reason `timeout`,
  exit 124.
- A step stopped after a signal closes the run `cancelled` with the reason `interrupted`,
  exit 1.

`qory run pool` stops a run with SIGTERM, and with SIGKILL 30 seconds later. The step gets
its 15 seconds when the agent's runtime stops within the 10 seconds of the default
`--stop-grace`. A longer `--stop-grace` takes time from the step, and SIGKILL ends it.

One repository can be pushed before another fails, and a push can succeed before its version
is stored. The branch is then past every version of the target's artifact. When Qory
Apiary has no record of the push (see The report of a push), the head of the branch is past
the commit the next run starts at, and the next run ends `failed` with the end code
`push_head_changed`, with the line that [The head check](#the-head-check) lists. To go on,
move the branch back to the commit that the second line of that text shows after
`Expected:`, or delete it when the text offers that. Both lose the commits on the branch that no version has. Moving it back works
when the `Expected:` line shows `the start commit`. When it shows `this run's last
push`, the text does not offer the deletion, and the next run starts at the newest push that
Qory Apiary recorded: moving the branch back works only when Apiary recorded that push, and
otherwise the next run stops at the head check again, with `the start commit`. A branch that is not on the forge, with `Head: none`, cannot be deleted:
the line starts with `Create the branch at the expected commit on the forge; it is not
there.` and has the `git push` command that creates it. It occurs when the work item has a
version or a pushed commit and the forge has no such branch. After a deletion that the text
offered, the next run creates the branch at `target_version`, not at the commit that the
deleted branch had.

On a run that can push, each of these lines stops the run after the setup, before the
agent starts, and closes it `failed` with `no_session`:

- `After the setup, the check of repository <path> failed, so the agent did not start:
  <cause>; the code is used`
- `The record of what the setup changed in <path> failed: <error>; the code is used`

When a push fails, the step's log has each `remote:` line of the forge as `qory run:
remote: <line>`, and each commit that did not reach the branch as `qory run: not pushed
from <path>: <commit> <subject>`, at most 50 of each, then `qory run: <n> further lines
left out`. A URL's login and password and the run's secret values are hidden.

Each of these lines fails the step. `<commit>` is the commit's first 12 characters:

- `The check of repository <path> failed, so qory committed and pushed nothing: <cause>;
  the code is used`, before any commit
- `The commit of what the agent left in <path> failed: <error>; the code is used`
- `The check that HEAD of <path> descends from commit <commit> failed: <error>; the code
  is used`
- `HEAD of <path> is at <commit>, which does not descend from commit <commit>, so a push
  would not be a fast-forward; the code is used`, when the agent replaced the commit the
  run started at
- `Set the branch to the expected commit or delete it; its head is not that commit.`, then a
  line indented by two spaces: `Branch <write_place.ref>. Repository <system>/<path>. Head:
  <head>. Expected: <commit>, <the start commit or this run's last push>. qory did not push.`
  Both commits are in full. Line 3 of the text, indented by two spaces, is `Setting the
  branch to that commit or deleting it loses the commits on it that no version has.` The text
  offers to delete the branch only when the next run creates it again: it is no person's
  branch, and the work item has no version of the repository and no pushed commit of a run
  that a person did not cancel. Otherwise line 1 is `Set the branch to the expected commit;
  its head is not that commit.`, and line 3 has no `or deleting it`. For
  `this run's last push`, line 4 is `Expected is this run's last push: moving the branch to
  it works only if Qory Apiary recorded that push.` When the branch is not on the forge, the
  text starts with `Create the branch at the expected commit on the forge; it is not there.`,
  has `Head: none` on line 2, and has no loss line, as no commit is on the branch. Its line 3
  is `Run git push <remote> <expected commit>:refs/heads/<branch>, where <remote> is the
  remote that points to <system>/<path>; fetch the commit first if the checkout has no such
  commit.`, with the values of line 2. For `this run's last push`, line 4 has `creating the
  branch at it` in place of `moving the branch to it`. The step
  pushes nothing in any repository, and ends the run as
  [The head check](#the-head-check) describes. A push that the forge rejects with the status
  `[rejected]`, such as a lease that no longer matches, ends the step with the same text,
  with the head read again
- `Keep .qory/outbox/ out of the commits of this run; qory pushed nothing.`, then four
  lines indented by two spaces: `A commit of this run has a path under .qory/outbox/.`,
  `Repository <system>/<path>.`, `Commit <commit>.` and `Path <path>.`
- `Start the run again: the list of the run's commits failed.`, then `Listing the commits of
  <path> from commit <start> to <head> failed: <error>. qory pushed nothing. The run code is
  used up.` indented by two spaces
- `qory could not read the head of the branch, so qory pushed nothing.`, then three lines
  indented by two spaces: `The read through the run's host proxy failed.`, `Repository
  <system>/<path>.` and `Cause: <error>; the code is used`
- `The read of the paths of commit <commit> of <path> failed, so qory pushed nothing:
  <error>; the code is used`
- `The run's host proxy did not open, so qory pushed nothing.`, then two lines indented by
  two spaces: `qory reads the head of the branch through the host proxy.` and `Cause:
  <error>; the code is used`
- `The push to <system> failed.`, then two lines indented by two spaces: `Repository
  <path>, branch <branch>.` and `Cause: <error>; the code is used`. The error is git's,
  such as `! [remote rejected]` when a rule or a hook on the system stops the update, a
  failed authentication, or a system that the run's gateway does not reach
- `The push was refused (403).`, then lines indented by two spaces:
  `One of these most likely stopped it:`, the three causes, and a last line with the error.
  The causes are `1. The run's push proxy refuses a push that is not a plain push to the
  refs of the push credential (for example a signed push or a push with push options),
  and qory pushes to refs/heads/<branch> (wall:push-ref).`, where `<branch>` is the branch
  of the folder that qory pushed, `2. The run's
  push credential has no item for /<path>.git/git-receive-pack on <system>, and the push
  proxy refuses every other host and path.`, `3. The forge stopped the push: its permission
  for the push credential, or a branch rule.` The last line is
  `The push of <path> to <system> returned 403: <error>; the code is used`

  A run whose push got this 403 closes `failed` with the reason `push_refused`.
- `The run's push proxy, through which qory pushes the run's commits, did not open:
  <error>; the code is used`
- `The run API is not reachable; the code is used`, then `<error>` indented by two spaces,
  before any push
- `Define <type> in the workspace's Artifact types, then run the round again.`, when the
  workspace has no artifact type of an output. After a push, a line indented by two spaces
  follows: `Before the round, delete branch <write_place.ref> of <path> on <system>.`
- `The version of the artifact <type> was not stored.`, then two lines indented by two
  spaces: `qory pushed branch <write_place.ref> of <path> on <system>.` and `Cause:
  <error>; the code is used`. With no push, the text is `The output <type> was not stored;
  the code is used`, then `<error>` indented by two spaces
- `The version of the artifact <type> may or may not be stored.`, then a line indented by
  two spaces: `qory pushed branch <write_place.ref> of <path> on <system>, and the request
  that stores the version ended with no response: <error>; the code is used`. With no
  push, the text is `The output <type> may or may not be stored.`, then a line indented by
  two spaces: `The store had no response: <error>; the code is used`
- the lines of [The outputs of a session](#the-outputs-of-a-session), when an output of the
  outbox cannot be read, filled or checked

#### The head check

Before the push, qory reads the head of `refs/heads/<write_place.ref>` on the forge, when
the target's `HEAD` is past the commit the run expected. The expected commit is the
start commit, or, after a push of this run, the commit of its last push. qory reads through
the run's host proxy, with the read credential, because the push proxy has the push
credential alone. The result is one of these:

- The head is the expected commit: qory pushes with no lease.
- The branch is not on the forge, and the run started at the checkout at `target_version`
  (no version of the target's artifact and no commit that a person did not cancel was
  pushed before) and has not pushed yet: qory pushes with no lease and creates the branch.
- The head is past the start commit, the run has not pushed yet, and the head is one that a
  run which a person cancelled pushed, as the work item's record lists it (one head for each
  push), or one that the run which wrote the start's version pushed after the start, with no
  version of that run to confirm it, and it descends from the start commit, and no kept commit
  is that head or below it without being the start commit or below it, as a commit on a side
  branch that the head merged is. A kept commit is a commit that
  `pushed_commits` lists for a run that a person did not cancel, other than the expected
  commit and except the commits that count as a cancelled run's. qory fetches the history of
  the branch head only when the record lists that head as one of these. It then checks that
  the head descends from the start commit, lists the commits that the head has and the start
  commit does not, with one `git rev-list` on that history and no further request to the
  forge, and checks that no kept commit is among them. A kept commit that the forge does not
  have is not among them. A
  span of more than 10000 commits is refused, as a head that changed. A head below, above or
  beside a recorded head, or one that the record does not list, is any other head, and the
  push stops with no fetch. qory pushes with
  `--force-with-lease=refs/heads/<write_place.ref>:<head>`, so the push replaces those commits only while the branch is still at the head
  qory read.
- Any other head (an unrecorded head, a recorded head after the run's first push, a recorded
  head that does not descend from the start commit, a recorded head with a kept commit at the
  head or below it and not at the start commit or below it, or a recorded head with more than
  10000 commits that the start commit does not have) or the branch missing where the run did
  not start at the checkout:
  qory pushes nothing, and the step fails with the line in the list above, which starts with
  `Set the branch to the expected commit`, or with `Create the branch at the
  expected commit on the forge` for a missing branch.

A push that the forge rejects with the status `[rejected]`, such as a lease that no longer
matches, also fails the step with that line, with the head read again. When the read of a
head fails, the step fails with the line `qory could not read the head of the branch, so
qory pushed nothing.`, also in the list above.

A head check that fails because the branch moved closes the run `failed` with the end code
`push_head_changed`, after a session that succeeded, failed or timed out; after a session that
failed or timed out, the exit code of the close is the session's. The run's time limit that cuts the
step after that failure does not change the close. A session that was interrupted or
cancelled keeps its end. A stop that lands after that failure closes the run `cancelled` after a
session that succeeded, and keeps the end of the session after one that failed or timed out. After a
session that did not succeed, any other failure of the step keeps the session's end, and a step that
a stop or the time limit cut closes the run as the sections above say.

#### The outputs of a session

The stage of a dispatched run lists its outputs in the factory's `process.yaml`, each an
artifact type and whether the stage requires it (see
[Outputs](../contracts/harness/v1/README.md#outputs)). qory writes them to `outputs.json`,
beside each `inputs.json` of the session: in the inputs folder `in/`, mode 0600, and in the
composed home, mode 0644. The push checks' copy of `inputs.json` has no `outputs.json`
beside it. The file is a list
in the stage's order, each entry with `type`, `required` and `schema`. `schema` is the
type's `json_schema` with each `$ref` to the primitives written out, or `null` for a type
that the composed `process.yaml` does not define. A stage with no output, and a run with no
run API, have `[]`. `inputs.json` has no `qory.outputs`.

A session writes each output to the outbox, the folder whose absolute path `inputs.json`
has as `qory.outbox`, a string, as the session sees it. If the session's image is the one
the run built (see [The build of the target's image](#the-build-of-the-targets-image)), or
one that the run's policy names by a reference, the wall shows the checkout at
`/workspace`. Then `qory.outbox` is `/workspace/.qory/outbox`, and each path of
`qory.start_commits` in the checkout is below `/workspace`; the push checks read the
paths on the machine. A run from a run code at the access `write` has `qory.outbox`
when it read its work item at the start, as every run of a work item does on an instance
with the feature `workflow_model`: `.qory/outbox` at the top of the checkout, or of the
working folder of a run with no repository. A run with neither a run code nor a run key has
it when the composed harness has a submit program, see [The submit program](#the-submit-program),
and the run may write and works in a copy of a git checkout with a commit: `.qory/outbox` at
the top of the copy. Any other run, such as a person's unwalled run or a read run, has no
`qory.outbox`.
For a run on the branch of its work item, qory adds the line `/.qory/outbox/` to the
checkout's `.git/info/exclude` once before the session starts, with the line `/.qory` that
the compose adds. That file is local to the clone and no commit has it, so `git add -A` and
`git commit -a` leave the outbox out. `git add -f` can still stage it: step 4 of the push
step stops that push.

Each type of the stage's outputs becomes a folder of the outbox. A type that is not a name of
`a-z`, `0-9` and single hyphens that starts with a letter, of at most 64 characters, stops the
run before its session:
`qory run: Report the run to the instance admin of Qory Apiary: an output type is no name.`,
then `The stage lists the output type <type>, not a name of a-z, 0-9 and single hyphens that
starts with a letter and has at most 64 characters; the code is used` indented by two spaces.

A run from a run code checks the `process.yaml` of each module that it fetched and that the
`qory.yaml` of the module's repository lists under `exports.modules`, as every command that
reads a checkout's `qory.yaml` checks it (see [A factory's
process.yaml](../contracts/harness/v1/README.md#a-factorys-processyaml)). A file
that does not pass stops the run after the compose, exit 2, with `<harness>: <cause>; the code
is used`, where `<harness>` is the workspace's harness or the checkout's harness, and the end
code `harness_invalid`. The cause shows the file
as `process.yaml in the module <module>`, for a shown harness too. A fetched module that no
`exports.modules` lists is not checked.

A type that the stage's outputs or `deliver` of the run documents list, and whose
`json_schema` in the composed `process.yaml` is not a JSON value, stops a run from a run code
before its session, exit 1: `qory run: Report the run to the instance admin of Qory Apiary: an
output's schema does not convert.`, then `The json_schema of artifact type <type> is not a
JSON Schema that qory can read: <cause>. The run code is used up.` indented by two spaces.

| Type | The session writes |
|---|---|
| a type with a `json_schema` | one JSON object, `<type>/<type>.json`, such as `pull-request/pull-request.json` |
| any other type, or a type that the composed `process.yaml` does not define | its files in the folder `<type>/` |

After a session that succeeded, after the push, qory stores one version of each output of
the stage that the outbox has. A session that failed, timed out, was cancelled or ended
`paused` stores nothing.

Before each session starts, session 1 and each later session of a shared run, qory removes
the outbox, `.qory/outbox` with all it has, and nothing else: an output that an earlier
session or run left there is never stored. A `.qory` that is a link, or an outbox that qory
cannot remove, stops the run before the session, exit 1: `qory run: Remove .qory/outbox,
then start the run again: a session starts with no outbox.`, then `Emptying the outbox in
<folder> failed: <cause>. The run code is used up.` indented by two spaces. A run that you
start with no run code, whose harness has a submit program, removes the outbox of its copy
the same way before the session: a text that a commit of the checkout has under
`.qory/outbox` opens no change request. Its second line ends after `<cause>.`

A type has `deliver` when `deliver` of the run documents lists it, with the `send` from
there. The composed `process.yaml` sets no `deliver` of a run from a run code: where it
differs, the compose step prints a line (see [What the run takes from the
response](#what-the-run-takes-from-the-response)). A type that `deliver` lists and the
composed `process.yaml` does not define stops the run before its session, exit 1: `qory run:
Define <type> in the harness's process.yaml: the run documents deliver it.`, then `The
composed harness defines no artifact type <type>, so qory cannot check or fill its output.
The run code is used up.` indented by two spaces. A harness with no `process.yaml` defines
no type, so a write run of a work item stops on any type that `deliver` lists.

First, qory reads each output, and fills and checks each output of a type with a
`json_schema`. For a run with a branch, qory does this twice: after it commits what the agent
left and before the push, with the local head, and again after the push, with the head that
landed. An output that fails before the push stops the step before any push: the commits stay
in the working folder, the forge gets none of them, and the run closes `failed` with the end
code `outputs_invalid`. An output that fails after the push adds the line `Before the round,
delete branch <write_place.ref> of <path> on <system>.`, indented by two spaces, and the run
closes `failed` with the end code `outputs_invalid` too. A run with no repository checks its
outputs once, before it stores any version: an output that fails closes the run `failed` with
the end code `outputs_invalid`. A run that closes `outputs_invalid` has `outputs` in its
`dev.qory.run.exited`: the type of the output that failed. A store that fails at the run API
closes the run `failed` with the end code `run_api_failed`. A version over the run API's
limits for a version gets the line `Fix the <type> output so that qory can read it.` below,
and the run closes `outputs_invalid`. Two failures of an output close the run with no end
code: a version that passes that check but whose request is over the limit once encoded,
which qory does not send, and a stored version whose files qory could not remove from the
outbox. A push check that cannot run, for another cause than its fetch, has no end code
either. An output that fails one of these checks stops the step before any version is
stored:

1. qory reads the files, at most the type's `size_limit` in all, or 10 MiB for a type with
   none. A type's folder of more than 100 entries stops the read before any file is read,
   with the cause `Push at most 100 files in one version of <type>. This version has <n>.` The read stays inside the checkout: a link as a file or as the type's folder, and
   a link that leads out of the checkout, end the read.
2. For a type with `deliver`, qory sets `target` to the run documents' target. It fills
   each member that the type's schema marks with `x-qory-fill` from what the run pushed to
   the target's repository, across all its sessions: `pushed-commits` gets the commits from
   the start commit to the head, oldest first, `pushed-head` the head, `pushed-base` the
   start commit, `pushed-branch` the branch and `pushed-base-branch` the default branch. A
   run that pushed nothing to that repository, such as one that changes nothing on a branch
   that an earlier run pushed, fills them from the branch as it stands: `pushed-head` is the
   branch's head, `pushed-base` the run's target version, and `pushed-commits` the commits
   from the target version to the head, without those of each base version that the run
   merged. A commit is a `reference` with the target's `collection` and the commit id as
   `address.path`. The session writes neither `target`, for a type with `deliver`, nor a
   marked member. A `qory artifact push` of such a type that sets a marked member gets the
   same line, see [A push that sets a member that qory
   fills](#a-push-that-sets-a-member-that-qory-fills).
3. qory checks the filled file against the type's schema.
4. For a type with `deliver`, qory checks that each file has at most 786432 bytes once
   filled: the next run of the work item reads the file to find its start commit.

A type that marks a member that qory fills, with any mark but `pushed-commits-left-out`,
gets no version when the run pushed nothing to the target's repository and:

- the run has no repository;
- the target is a change request's branch;
- the branch has no commit past the run's target version and the base versions that the
  run merged;
- qory could not read the branch's history in the fetch step, which then prints `qory run:
  inputs.json has no qory.branch_base; the run goes on.`, or git fails to list the
  branch's commits.

A type that marks `pushed-commits` gets none when the push lists no commit. A type whose
only mark is `pushed-commits-left-out`, which Qory Apiary sets,
gets its version either way. qory then prints `qory run: stored no <type>
output: the run pushed no commits to the target.`, then `Target: <system>/<path>` indented
by two spaces, and the output stays in the outbox until the next session starts.

qory checks an output that exists. Qory Apiary checks that the outputs that the stage requires
exist when the stage's last session succeeds. A session may end with no output: qory pushes its
commits, as after every session, and the missing output does not change how the run closes.

Then, for each output, qory:

1. Runs the type's push check, see [Commands of a work item](#commands-of-a-work-item).
2. Stores the version: for a type with `deliver`, in the artifact named `t-` and the first
   32 lower-case hexadecimal digits of the SHA-256 of the target's `collection`, such as
   `t-e047707709a59e682f6b3df0e394d0bb` for `R_kgDOExample1`, so each target has one
   artifact of the type, and in the artifact `main` for any other type.
3. Removes the version's files from the outbox, and the type's folder when it is empty
   then. A file that the version does not have, such as a second file beside
   `<type>/<type>.json`, stays.

A run with no repository pushes nothing, and prints `qory run: stored the <type> output; the
run has no repository to push.` for each output that it stores, such as `qory run: stored the
reply output; the run has no repository to push.`

Each of these lines fails the step, and the run closes `failed`, exit 1. Each line but the
last closes the run with the end code `outputs_invalid`, before and after the push. The last
line comes after qory stored the version, and the run closes with no end code. After the
push, a call to the run API that fails, such as the store of a version or the fetch of a
push check, closes the run with the end code `run_api_failed`. `<type>` is the output's
type:

- `Remove <member> from the <type> output: qory fills it at the push.`, where `<member>` is
  `target` or a marked member
- `Fix the <type> output: it breaks its schema at <place>.`, where `<place>` is the first
  place in the file that the schema does not allow, cut to 29 characters
- `Write the <type> output as one JSON object: the file is not one.`
- `Cut the <type> output to at most 786432 bytes: the next run starts from it.`, then `With
  target and the members that qory fills, <file> has <n> bytes.` indented by two spaces
- `Fix the <type> output so that qory can read it.`, then the cause indented by two spaces,
  such as `the output has more than <n> bytes`
- `The outbox still has the output <type>; the code is used`, then `qory stored the output
  and could not remove the file: <error>` indented by two spaces

A module manifest can declare `submit_program`, a command of the module: a file in the
module, then its arguments (see `contracts/harness/v1/README.md`). A composed harness has at
most one, and a second declaration fails the compose. The run's documents and the adapter's
start-up have no member for the module of a submit program. The integrations repository's
contract for the program is `contracts/run/v1/submit-program/README.md`, with its names in
`contracts/submit_program.go`. A run with neither a run code nor a run key gets the program
from a module that the `qory.yaml` of the person's checkout composes, and a run from a run code
runs no program.

#### A fault file of the harness

A session that stopped on a fault of the harness's setup, such as a checks script that cannot
run, writes `fault.json` to the outbox in place of a verdict: one JSON object with two
members. `reason` is one line of 1 to 500 characters. `module` is the name of the module
whose code wrote the file, 1 to 64 characters. An example is `{"reason": "The checks script
exited 2: install the test runner in the stack's image.", "module": "core"}`. The schema is
`contracts/harness/v1/fault.schema.json`. The outbox is out of every commit, and the next
session starts with an empty outbox.

qory reads the file once the session ends, before the full suite and the hooks at the
session's end. With the file there, qory runs no full suite, runs no hook at the session's end, stores no output and starts no later
session of the run. The push step commits what the agent left, runs the check for keys and
the scope check, merges the base in a run that does so, and pushes, as after a session that
timed out. After a session that succeeded, the commit's body line is `The run ended failed:
harness_invalid.` The step then fails, and its log and qory's output get the module and the reason:

```text
qory run: Fix the fault that the harness's <module> module reports: <reason>
  The harness left .qory/outbox/fault.json, so qory stored no output.
```

When the push fails, or a check stops it, the lines of that error follow these two, and the
run closes as after a push that passed. In a run that merges the base, the step of kind
`push` fails with the fault, or the step of kind `commit` when a check stops the push.

The run closes `failed` with the end code `harness_invalid`: exit 1 after a session that
succeeded, and the session's exit code after one that failed. A session that timed out, was
cancelled or ended `paused`, or failed with a reason such as `model_key_unauthorized`, keeps
its close. A signal that cuts the step keeps the close that the step would have without
the fault file: `cancelled` with `interrupted` after a session that succeeded, and the
session's close after one that did not. After a session that succeeded, the run's time limit
that cuts the step closes the run `cancelled` with `timeout`; after one that failed, the run
still closes `harness_invalid`. In qory's output, the fault's lines come before the line of
the cut step. The log of a cut step has neither.

A run that closes `harness_invalid` on a fault file that qory read, or on a reviewer with no
valid report (see [A reviewer with no valid report](#a-reviewer-with-no-valid-report)),
has `fault` in its `dev.qory.run.exited`: `module`, the file's module or the module of the
reviewer's agent, and `from`. `from` is `qory` when the module's git source is the Qory harness,
`github.com/qoryai/harness`, at any ref, and `workspace` for any other module, a path module included. `core` and the modules of the
stack that `qory.yaml` extends count by the source of that stack. A module that the
session's compose did not list is `qory`. Any other close has no `fault`.

qory reads at most 10485760 bytes of the file, as for an output. A file that breaks the
schema, a link, a file that is not a regular file and a larger file close the run the same
way, with this line 1 in place of the reason's:

```text
qory run: Fix the fault file of the harness to match contracts/harness/v1/fault.schema.json. The harness left a fault file that qory cannot read: <cause>.
```

`<cause>` is one of `the file is not JSON`, `the file is not one JSON object`, `the file has
no reason`, `the file has a member other than reason and module`, `the reason is not a
string`, `the reason is empty`, `the reason has more than 500 characters`, `the file has no
module`, `the module is not a string`, `the module is empty`, `the module has more than 64
characters`, `the reason is more than one line, or has a control character`, `the file is a
link, or not a regular file` and `the file has more than 10485760 bytes`. A `.qory` or an
outbox that is not a folder or that is a link has no fault file. A review session has no
outbox, so qory reads no fault file after it.

A full suite that did not start or did not run, with a cause the agent cannot fix, ends the
run the same way, whatever the agent's verdict, but the commit of what the agent left has no such
body line, since qory made it before the suite: qory posts no verdict for the suite, and the
suite's line, such as `The full suite did not start, because its container did not
start.`, takes the place of both lines above. A run with findings has posted the suite's
finding by then.

A run with neither a run code nor a run key that has a submit program reads the file in its
copy once the session ends. With the file there, the run's commits come
back to your repository, and qory runs no push check, pushes nothing and starts no program.
The run's record closes it `failed` with `harness_invalid`, as above, and qory exits 1, or
with the session's exit status when that is not 0. Line 2 of the line is `The harness left
.qory/outbox/fault.json, so qory pushed nothing.` Such a run has no push
step, so the line goes to qory's output alone.

#### The submit program

A run from a run code runs no submit program. Its push step pushes, and stores the outputs of
the session (see [The outputs of a session](#the-outputs-of-a-session)). qory starts no
program, no container, no relay and no write token for the forge's API: the push proxy serves
git's push alone, and the forge's adapter opens or updates the change request from the stored
version of the pull-request output.

A run with no run code has no work item and no run API, so qory stores no output for it. The
steps below are for a run with neither a run code nor a run key. A run with a run key and no run
code runs no submit program: qory pushes nothing for it and prints no line of these steps.
After the run's commits are back in your repositories on a branch `qory/run-<run id>`, qory
pushes the head commit of that branch for each repository, as it was when the checks ran, to
the push address of the remote `origin` (`git remote get-url --push origin`, after git's
`insteadOf` and `pushInsteadOf` rewrites), with your git login and configuration. qory pushes to
`origin` by its name, so git applies its rewrites once, and the push goes to the address that the
checks and the program got. The push has no force, no pre-push hook, no submodule push and no tag that follows the commit.

The remote must have one push address. With two or more, qory pushes nothing and prints `qory
run: Remove the extra push addresses of remote origin, so it has one.`, then these lines
indented by two spaces:

- `The remote origin has <n> push addresses, so qory pushed nothing.`
- `Branch: <branch>.`
- `List the configured addresses and the file of each with git config --show-origin --get-all
  remote.origin.pushurl, or with git config --show-origin --get-all remote.origin.url when that
  prints none.`
- `Do not use git remote get-url --push --all: it shows the addresses after the insteadOf
  rewrites of git.`
- `For each file that --show-origin shows (the path after file:), run git config --file <file>
  --unset-all remote.origin.pushurl in the top folder of the repository. Put a path with
  spaces in quotes, and edit a file by hand when git prints its path in double quotes. Exit
  status 5 means that file has no pushurl value. The system file usually needs administrator
  rights.`
- `If --show-origin shows command line: instead of a file, run unset GIT_CONFIG_COUNT
  GIT_CONFIG_PARAMETERS (fish: set -e GIT_CONFIG_COUNT GIT_CONFIG_PARAMETERS) in the shell that
  runs qory, then run qory again.`
- `Then run git remote set-url --push origin <address> with the address to keep.`

Git has one push address for each `pushurl` value, and with no `pushurl` it has one for each
`url` value. The commands leave one push address in each case: several `url` values, and
several `pushurl` values in any file that `--show-origin` shows: the repository file,
`config.worktree`, a file that `include.path` or `includeIf` pulls in, the global files
(`~/.gitconfig` and `~/.config/git/config`, which git reads together) and the system file.
`git config --global --unset-all` is not in the text: it writes to `~/.gitconfig` when that file
exists, and then leaves the values of `~/.config/git/config`. A value that the environment
variables `GIT_CONFIG_COUNT` (with its `GIT_CONFIG_KEY_<n>` and `GIT_CONFIG_VALUE_<n>`) or
`GIT_CONFIG_PARAMETERS` set shows as `command line:`, counts as a push address, and is in no file.
`git remote set-url --push origin <address>` alone
fails when the repository file has several `pushurl` values (`remote.origin.pushurl has
multiple values`), and adds one more value when another file has them.
`git remote set-url --delete --push origin <address>` is not in the text: it reads its address as
a regular expression that matches part of an address, so deleting `.../p1` also deletes
`.../p10`.

If qory cannot read the branch or the push address of `origin`, it pushes nothing and prints `qory
run: Fix the cause below, then run again: qory could not read the branch or its origin.`, then
`qory pushed nothing.`, `Branch: <branch>.` and `Cause: <cause>` on
lines indented by two spaces.

The push address must be a
host and a repository path of a forge, over `https`, `http`, `ssh`, `git` or the form
`git@host:owner/repo`, with a host name of dotted labels of letters, digits and hyphens, which qory writes in lower case, so `GitHub.com` is `github.com`. Any other address, such as
`file://`, a path or a host with no dot, stops the run the same way with `qory run: Set remote
origin to a forge repository address, then run again; qory pushed nothing.`, then the
branch and the cause on lines indented by two spaces. No line contains the
address. `QORY_SUBMIT_SYSTEM` and
`QORY_SUBMIT_PATH` come from that address.

The order is fixed: the checks of every repository, then the pushes of every repository, then
the program of each pushed repository. The program never pushes: it opens the change request and prints
the address of each commit. This holds whether the session passed or not, as for a run from a run code. For a session that did not pass, or that
wrote no text in its pull-request output, the program gets `QORY_SUBMIT_DRAFT` `none` and opens
no change request.

The session writes the change request's text and the ledger step of each commit to the pull-request
output, `.qory/outbox/pull-request/pull-request.json` in the copy, under the folder in
`qory.outbox`. qory reads `title`, `text` and `steps` of this JSON, and no other member:

```json
{"title": "Add an orders page", "text": "The page lists open orders.",
 "steps": [{"commit": "<full commit id>", "step": "<ledger step>"}]}
```

A commit gets the step of its entry in `steps`, whose `commit` is the full commit id, 40 or
64 lower-case hexadecimal digits, and whose `step` is the id of a ledger row, such as
`deliverable:d-1`, `fix:f1`, `plan`, `checks`, `small-change` or `script:scenario-2#3`. Any
commit with no entry gets the step `unreviewed`. That includes the commit that qory makes of
what the agent left, so a run that reached its time limit has the edits it left as one
commit with the step `unreviewed`. A step for a commit that this run did not make is not
used.

qory reads the file only when it is a regular file of at most 262144 bytes, and it reads it
inside the copy: a link at any part of the path that leads out of the copy ends the read. A
link inside the copy is followed, and the file at the end must itself be a regular file: a
link as the file ends the read as well. qory never waits on a pipe at the path: it reads the
kind of the file first and opens it without blocking. With no file, the change request has no text,
so qory opens none, and each commit is `unreviewed`. With a file that qory cannot read, the
change request has no text and no steps, and qory prints `qory run: Fix the pull-request output:
qory cannot read it.`, then two lines indented by two spaces: `File:
.qory/outbox/pull-request/pull-request.json.` and `Cause: <cause>`. `<cause>` is `the path is
not a regular file`, `the file has more than 262144 bytes, and qory reads at most 262144`,
`the file is not JSON: syntax error at byte <n>`, `the member <text or steps> of the file has
the wrong type`, `the file is not JSON of the form of the pull-request output`, or the error
of the file read. The cause has no character or value of the file.

qory also checks the file against the limits of a change request, and drops the part that is over a
limit and keeps the rest. The text is dropped whole when its `title` has more than 256
characters, has a control character (Unicode category Cc, such as a tab or a line end), a
format character (category Cf, such as a bidirectional control, a zero-width space or a tag
character) other than U+200C and U+200D, or U+2028 or U+2029, or has no character that is
not a space, U+200C or U+200D. U+200C and U+200D, as in an emoji sequence, stay in a title.
The text is dropped whole too when its `text` has more than 20000 characters, a NUL
character, a qory marker line (`<!-- qory:start -->` or `<!-- qory:end -->`,
alone on a line, or followed by spaces, tabs or a carriage return), a control character
other than tab, line feed and carriage return, a format character other than U+200C and
U+200D, U+2028 or U+2029. A step is dropped when it has more than 128 characters or one of
these characters, and so is a step whose `commit` is not a full commit id of 40 or 64
lower-case hexadecimal digits. Its commit is then `unreviewed`. qory prints `qory run: Fix
the pull-request output: qory dropped parts of it.`, then one line
indented by two spaces for each part: `Title: <n> characters, over the limit of 256. qory
dropped the text.`, `Description: <n> characters, over the limit of 20000. qory dropped the
text.`, `Title: has a control character at character <n>. qory dropped the text.`,
`Description: has a NUL character at character <n>. qory dropped the text.`, `Remove the
character <U+code point> at character <n> of the description. qory dropped the text.`,
`Description: line <n> is a qory marker line. qory dropped the text.`, `Step
of commit <commit>: has a control, invisible, direction or separator character. qory dropped
the step.`, `<n> further steps have a control, invisible, direction or separator character.
qory dropped them.`, `Title: has no character that is not a space, U+200C or U+200D. qory
dropped the text.`, `<n> step keys are not a full commit id of 40 or 64 lower-case
hexadecimal digits. qory dropped them.`, and `Step of commit <commit>: <n> characters, over
the limit of 128. qory dropped the step.`, for at most 5 steps, then `<n> further steps are
over the limit of 128 characters. qory dropped them.` It prints no content of the file. The
run never fails because of the file.

Two push checks must be registered by name before qory pushes: `key` (a key or a secret value in
the run's commits) and `scope` (a change to a file that the session may not change). If one
fails, qory pushes nothing and runs no program, and prints `qory run: Fix the cause below, then run
again: a push check stopped the push.`, then `qory pushed nothing.`, `Branch: <branch>.` and `Cause: <cause>` on lines indented by two spaces. A push that fails prints `qory run: Fix the cause below, then run
again: the push failed.`, then the branch and the cause, and leaves that repository out of the program.

If the push lands and qory then cannot list the run's commits on the branch, it runs no program
for that repository and prints `qory run: Open the <noun> by hand: qory could
not list the pushed commits.`, then `Branch: <branch> in <folder>.` and `Cause: <cause>` on lines
indented by two spaces. Programs of other repositories of the run may have run. The branch is
on the forge with the run's commits. A second run does the work again on a new branch, so open
the change request for this branch by hand.

In this build neither check is registered, so a run with no run code and no run key pushes
nothing, runs no program and prints `qory run: Push each branch by hand: the key and scope push
checks of qory run are not registered.`, then `qory pushed nothing.` and one line `Branch: <branch> in <folder>.` for each repository
with commits, on lines indented by two spaces. `<branch>` and `<folder>` are the values of the line
`the run's commits are on <branch> in <folder>.` for that repository. These are the two checks
that `qory run` needs for a run with no run code, not the push checks that `push-checks.json`
lists for a run from a run code. A run with no run code and no run key opens no change request
until the checks are registered.

When the program returns a change request for a repository, qory prints `<Noun>: <address>`
on standard output, one line for each such repository in the order of the repositories, as the last lines of
`qory run`, after the line `qory run: the record is in <folder>`. The address is the `draft_url`
that qory accepted: `https` on the repository's system, of the characters that RFC 3986 allows,
so it has no control character. A repository with no change request, whose program failed before it
printed all five `draft_` lines, whose program timed out, was killed or exited with a status
other than 0, 1 or 2, whatever it printed, or whose lines qory could not use, prints no line. A program that printed all five lines and then exited with 1 or 2 has a change request, so
its line is printed. The `<Noun>: <address>` lines are for a person to read. Standard output also has
the output of the session, which can print a line that looks the same, so a script must not take
such a line as the record of a change request.

`<noun>` in a line of this section is the word for one change request at the repository's
host, and `<Noun>` is that word with a capital letter. The word comes from the integration
of `forager.yaml` that the run's policy selects, whose credential `hosts` contain the host and
whose `change_nouns` has a word for `pull-request`, such as `pull request`. With no such
integration, the word is `change request`.

qory runs the command once for each repository that it pushed, in a new empty folder, with the
arguments that the manifest's `submit_program.command` lists after the program's path, and with
standard input closed. The program runs in a new session, with no controlling terminal, so it
cannot ask a question; at its end qory kills what it left running. It gets the environment of
the person who runs `qory`, so the login of the forge's command line (`gh auth login`, or
`GH_TOKEN`), `HOME`, `SSH_AUTH_SOCK` and the proxy variables are the person's. It gets no variable
whose name starts with `QORY_`, such as an access key, a server secret or a run key of `qory`,
also none that the person's shell has for the inputs, and gets `GIT_TERMINAL_PROMPT=0` and
`GH_PROMPT_DISABLED=1`. It gets these variables, as the submit program contract of the
integrations repository lists them (`contracts/run/v1/submit-program/README.md`):

| Variable | Value |
|---|---|
| `QORY_SUBMIT_SYSTEM`, `QORY_SUBMIT_PATH` | The repository's `system` and `path`. |
| `QORY_SUBMIT_BRANCH` | The branch that qory pushed, the head of the change request. The program reads the name and assumes none. |
| `QORY_SUBMIT_BASE_BRANCH` | `base.branch`, the branch that the change request is based on: the branch that your checkout of the repository is on when the run ends. Not set for a detached HEAD. |
| `QORY_SUBMIT_BASE_COMMIT` | `base.commit`. |
| `QORY_SUBMIT_COMMITS` | The commits of the repository, oldest first, the head last, separated by single spaces. The program is not run for a repository with more than 100 commits. |
| `QORY_SUBMIT_DRAFT` | `open`, or `none` when the session did not pass or wrote no text in its pull-request output. |
| `QORY_SUBMIT_TITLE`, `QORY_SUBMIT_DESCRIPTION_FILE` | The `title` of the text, and the path of a file of mode 0600 with its `description`. Not set for `none`. |

qory gives the program no credential, no token and no proxy address. The program may
run for 120 seconds. qory prints at most 20 lines of its standard error, masked and of at most
300 characters each, with the prefix `qory run: submit program: `, and none of its standard
output. The program prints its result on standard output, one line for each fact, each ending in
a line feed or a carriage return and a line feed: `draft_number`, `draft_url`, `draft_title`,
`draft_state` (`draft`, `open`, `closed` or `merged`) and `draft_action` (`opened`, `updated`
or `kept`, and `kept` for a change request that is `closed` or `merged`), each with its value after one
space, and `commit_url <commit> <address>` for the base and each commit. qory takes the five
`draft_` lines as the change request, only when each is there once and valid, and each address as the
`commit_url` of the repository, its `base` or its commit. A run with no run code and no run key keeps no record
of them. A number is a whole number from 1 to
9223372036854775807 with no leading zero, a title is UTF-8 of at most 256 characters with a character that is not a space,
no control character, and none of U+00AD, U+061C, U+180E, U+200B, U+200E, U+200F, U+2028,
U+2029, U+202A to U+202E, U+2060 to U+2064, U+2066 to U+2069, U+FEFF and U+FFF9 to U+FFFB
(the contract's rule for a line; U+200C and U+200D are allowed, and qory drops a title
with any other format character, or with no character that is not a space, U+200C or U+200D, before the program runs), and an address is `https` on the
repository's `system`, with a path, at most 2048 characters, of the ASCII characters that RFC
3986 allows, and with no user, port, query or fragment. qory leaves out a line, and prints
`qory run: The submit program printed a line that qory cannot use, so qory left it out.` with
`Line <n>: <reason>.` on a second line, for at most 5 lines: a line with a key that is not
listed, no value, a control character or no final line feed, a repeated `draft_` key or address, an
address of a commit that qory did not give the program, any `draft_` line when `QORY_SUBMIT_DRAFT`
is `none`, each `draft_title` line with a control or format character other than U+200C and
U+200D, or with only spaces, U+200C and U+200D (the cause is `the title has a control or format
character, or only spaces, U+200C and U+200D`), and each `draft_` line of a change
request that lacks one of the five, which includes the `draft_` lines of a change request whose title qory left
out. When the program ends, qory
prints one of these, each with line 1 as the cause, then lines indented by two spaces:

- `qory run: The submit program failed, so qory has no <noun> address.`, `Exit code: <code>.`
- `qory run: The submit program ran past its limit, so qory has no <noun> address.`,
  `Limit: <limit>.`
- `qory run: The submit program did not start, so the repository has no <noun>.`, `Cause:
  <cause>`
- `qory run: The submit program did not run, so the repository has no <noun>.`, `Cause:
  <cause>` The cause is a repository with
  more than 100 commits, or a folder or file that qory could not make. The reason has `"exit":
  1`, as for a program that did not start.
- `qory run: The submit program did not print all draft_ lines, so qory has no <noun>
  address.`, `Exit code: <code>.`

After exit 3 qory prints no more than the program's standard error lines, which start with the
login command, so the person sees `qory run: submit program: Run `gh auth login`, then `qory run`
again.` for a forge whose command line is `gh`.

The program's exit status shows how it ended:

| Exit | The change request of the repository |
|---|---|
| 0 | The addresses and the change request of the lines. With no change request in the lines, `{"none": "program-failed", "exit": 0}` in place of `no-program`. |
| 1 | The addresses and the change request of the lines, a call to the forge having failed. With no change request in the lines, `{"none": "program-failed", "exit": 1}` in place of `no-program`. |
| 2 | The same as 1 with `"exit": 2`: the program found its input wrong. |
| 3 | No line is read, and `{"none": "login-needed", "exit": 3}`: the person has no login of the forge's command line. The program prints the command that logs in as the first line of its standard error, for `gh`: ``Run `gh auth login`, then `qory run` again.`` The branch stays pushed. |
| another status, a signal, or the program did not start | No line is read, and `{"none": "program-failed", "exit": 1}`. |
| it ran past 120 seconds | No line is read, and `{"none": "program-timeout"}`. |

A repository whose change request is not `no-program` keeps that value and gets the addresses alone. The
program cannot change the branch, the verdict, the text, a commit or a step: qory reads
nothing back from it but the lines of its standard output.

`base.branch` is the branch that a change request of the run is based on, one name for each
repository. For a run with no run code and no run key it is the branch that your checkout of the repository is
on when the run ends, such as `main`; for a detached HEAD there is none. A repository whose
branch name qory could not read, or whose name has more than 255 characters, has no
`base.branch`.

#### The report of a push

After a push that moved a place, and before it stores the outputs, the step reports
the push to Qory Apiary. qory sends the report over the link of the run's gateway, which
forwards it to `POST /v1/runs/<run id>/pushed-commits` and signs the request. The run API
client that the agent and the other steps use does not carry this report. The body is
`{"repositories": [{"system", "path", "collection", "write_path", "commit"}]}`: each place that
the push moved, with its head commit as 40 or 64 lowercase hex characters. A push of more
than 64 repositories, or a body of more than 65536 bytes (the limit of Qory Apiary), is
reported in several calls of at most 64 repositories and 65536 bytes each, one after the
other, in that order. A push that moved no repository, as one after a session that committed
nothing, sends no call. Qory Apiary lists each reported commit on the run, and a repeat of a
commit is a no-op, so a call is safe to send again. The report is also sent when a later
repository's push failed: the repositories that landed are reported, and that push's line
stays the run's line.

Each send waits at most 65 s: the gateway waits 60 s for Qory Apiary (`server.HostCallTime`),
not counting a reopen of the run, and the 5 s more let the gateway's response arrive first.
Forager's session waits up to 4 minutes for one call, a reopen of the run included, so a send
that qory cuts at 65 s is still inside that wait. A cut send is sent again with the same body.
A repeated report is safe: Qory Apiary records the same commit for the same run and place
once, and returns 204 again. A send that got no response within its 65 s, or a response
with a status of 500 or above (the gateway's 502 `apiary_unavailable` and 503 among
them) or 429, is sent again with the same body, after 1, 2 and 4 seconds, then every
8 seconds, for up to 2 minutes. Qory Apiary's 401 does not pass the gateway, and its 410
arrives as 502 `apiary_unavailable`: both are sent again. Then:

- 409 `run_ended` from Qory Apiary, or 410 from the gateway (the run ended during the call):
  qory pushes and reports nothing more, starts no later session, and prints one line. For
  Qory Apiary's 409 `run_ended`, or a 410 that Qory Apiary sent, it is `qory run: Qory Apiary
  ended this run, so qory pushes nothing more and no later session starts.` For a 410 that
  the gateway sent, whose code is `run_closed`, `stopped` (the run's starter ended the run),
  `session_lost` or `batch_refused`, it is `qory run: The run ended (<code>), so qory pushes
  nothing more and no later session starts.` A second line follows either one: `qory run: The
  last push is on the branch, and Qory Apiary did not record it.` The push that the report was
  about is on the forge, and Qory Apiary has no record of it. The step exits `succeeded`, and
  the run closes with the end that was recorded, as for a run that
  Qory Apiary closed during its session. When a later repository's push failed too, qory
  prints that line as well, and the step fails with the push's error.
- The run is already closed, so Forager sends nothing (`session.ErrRunClosed`: `Run.Close`
  began or the gateway closed the run): qory sends the call once, with no wait, and prints
  the same two lines as for a 410 with the code `run_closed`. qory sends no end code,
  because the run is closed. An error of an open run not from Qory Apiary is
  not this case, and fails the step as any other error with no status does.
- Any other 4xx status, the gateway's 413 `payload_too_large` among them, or the retries used
  up: the step fails, the run closes `failed` before the next session, and qory prints
  `qory run: Qory Apiary did not record the last push.`, then
  `  qory pushed <commit> to <branch>.`, then `  Qory Apiary returned <status>:
  <message or code>`. For a status that the gateway returned, not Qory Apiary, the last line is
  `  The gateway returned <status>: <code>`, with the name of the status in place of the
  code when the response has none, as `Service Unavailable` for a 503 with no body. For a
  request with no response, or one that a stop or the time limit cut, the last line is `Qory
  Apiary sent no response: <cause>`. No line has a step to retry. `<commit>` is the first
  commit of the call that failed. The pushed commits stay on the forge, and no output is
  stored. The run closes `failed` with the reason `push_not_recorded`.

A removal of the setup container that failed runs no step: qory commits nothing and pushes
nothing, and the run ends as a failed step ends it, with this line:

- `The setup container of this run was not removed, so a process in the container could
  write the working folder, and qory pushed nothing: <error>; the code is used`

A step that the time limit or a signal stopped prints one of these, where `<cause>` is `qory
run got a second signal`, `qory run got <signal>, and the step reached its limit of 15s`,
`the step reached its limit of 2 minutes`, or `the run reached its time limit of <limit>`:

- `The push step was cut: <cause>, and the run's commits may not have reached the branch;
  the code is used`
- `qory pushed branch <write_place.ref> of <path> on <system>, and the push step was cut:
  <cause>. The versions of the outputs may or may not be stored; the code is used`
- after a fault of the harness, when the push landed: `qory pushed <path>, and the
  push step was cut: <cause>; the code is used`

### Runs of a node pool

`qory run pool` runs a node pool's runs on this machine. It starts each run in `work/` of
the run's folder, `pool/runs/<dispatch id>` in qory's state directory, with `qory run
--run-code-file /dev/fd/3 --gateway <gateway_url> --home <the run's folder>/home`. The run
composes its harness under `home/` of that folder, outside `work/`. Once the run ends,
the pool removes the run's folder and the harness home in it, so no later run on the
machine reads that harness.

A run can outlast the pool: after a crash of the pool, or after a second SIGINT or
SIGTERM, which ends the pool at once. The pool locks `run.lock` in the run's folder
before the run starts, and passes the lock's file to `qory run` as descriptor 4. The
lock stays held while `qory run`, or a program it started, still runs. `qory run`
starts in a new session, whose id is its process id. Once `qory run` started, the pool
writes that id and the start of `qory run` to `run.session` beside the lock: on Linux,
field 22 of `/proc/<pid>/stat` in clock ticks, and on macOS the process's start as
seconds and microseconds. When the pool starts, before it acts on a run of the
journal, it checks that run's lock:

1. If the lock is held, the pool stops the run: it logs `a qory run of the dispatch is
   left from before the pool started, so the pool stops it`, and sends SIGTERM to each
   process of the run's session, in any process group. If the run still holds the
   lock 30 seconds later, the pool lists the session's processes again and sends
   SIGKILL to each, up to 3 times while new processes appear. While the run stops, it
   counts against `pool.runs`. Before each signal, the pool checks that the session is
   the run's:
   - A process of the session was in an earlier list of it that the pool proved to be
     the run's, and has the same start as then. The session has had processes since
     then, and no process gets the id of a session that has processes.
   - The process whose id is in `run.session` has the start in `run.session`: it is
     `qory run`.
   - On Linux, no process has that id, and a process of the session has `run.lock`
     open, matched by device and inode in `/proc/<pid>/fd`. On macOS, the pool does
     not read which files a process has open, so a session whose `qory run` ended
     before the pool started gets no signal.

   Otherwise the pool sends no signal, or no further signal once SIGTERM went out, and
   waits 30 seconds for the lock: a process with another start has the id, the session
   has no process, or none of its processes was in an earlier proven list or has
   `run.lock` open. A program that the run starts in a new session, as `setsid` does,
   is outside the run's session and gets no signal.
2. If the lock is still held after these waits, the pool logs `stop the programs that
   hold run.lock in the dispatch's folder, then restart the pool: a qory run left from
   before the pool started still holds that lock, so the pool keeps the dispatch for its
   next start and reports no gone`. The run keeps its place in `pool.runs`. If the pool
   cannot try the lock, for example because `run.lock` is a link, it logs ``make
   `<the run's folder>/run.lock` a regular file the pool's user can open, then restart
   the pool: the pool could not lock it (<error>), so it keeps the dispatch for its
   next start and reports no gone``. If the pool is stopped
   during the waits, the waits end, and the pool keeps the dispatch for its next start.
3. Once the lock is free, the pool removes the containers and networks the run's wall
   left, as `qory run resend` does. If the removal fails, the pool logs `remove the
   containers and networks with the label dev.qory.run=<run_id> from the container
   engine: the removal of the wall of a qory run left from before the pool started
   failed; the pool reports the machine as gone all the same`.
4. The pool reports the run's machine as gone.

The `pool` section of the pool's `forager.yaml` sets what the pool runs by:

```yaml
pool:
  runs: 1                             # how many runs this host runs at once; 1 when not set
  registry: localhost:5001/qory-env   # the image name the builds are pushed under
  run_config: /etc/qory/pool-runs     # each run's XDG_CONFIG_HOME, an absolute path
```

Without `pool.runs`, the pool runs one run at a time on this machine. With `pool.runs`
above 1, runs share the machine's processors, memory, disk and network at once, so the
runs' `forager.yaml`, `<pool.run_config>/qory/forager.yaml`, must limit the processes and
the memory of each run's containers (see Limits in [The wall](#the-wall)):

```yaml
wall:
  pids_limit: 4096                    # at most 4096 processes in each container
  memory: 14g                         # at most 14 GB of memory in each container
```

If `pool.runs` is above 1, set `wall.pids_limit` and `wall.memory` in the runs'
`forager.yaml`; otherwise the pool exits 2 before its first claim, with this error:

```text
set wall.pids_limit and wall.memory in <pool.run_config>/qory/forager.yaml: with pool.runs above 1, runs share this machine, and a run without both limits can take the processes and memory the others need
```

Each run's `HOME` is `home-user/` of the run's folder, mode `0700`, which the pool makes
empty and removes with the folder. `XDG_CONFIG_HOME` stays `pool.run_config`. So a run
reads none of these files under the `HOME` of the user the pool runs as:

- the registry logins of `~/.docker/config.json`;
- the Docker contexts of `~/.docker`: set `DOCKER_HOST` for an engine other than the
  default;
- the git configuration of `~/.gitconfig`.

A run still reads `pool.run_config`, and the files that its `forager.yaml` names, also
when they are under that `HOME`.

The pool stops before its first claim when the runs' `forager.yaml` sets `wall.mounts`,
since every run would see the paths it lists, with exit 2:

```text
remove wall.mounts from <pool.run_config>/qory/forager.yaml: every run of the pool would see the paths it lists, so the runs would share them
```

The pool also stops before its first claim, with exit 2, when the runs' `forager.yaml`
sets no `wall.engine_proxy_file`, so that the engine pulls each run's image through that
run's gateway (see The engine proxy in [The wall](#the-wall)):

```text
set wall.engine_proxy_file in <pool.run_config>/qory/forager.yaml, as The engine proxy in docs/run.md shows: without it, the engine pulls each run's image over this machine's network, not through the run's gateway
```

When the runs' `forager.yaml` sets `wall.prebuild_image`, each claim sends the `ref` of
the `wall.images` entry it names, so Qory Apiary builds again a target's image that
another prebuild image built. The pool stops before its first claim, with exit 2, when
that `ref` is not pinned by its digest:

```text
<the pool's forager.yaml>: pool.run_config is <pool.run_config>, whose forager.yaml's wall.images.<name>.ref is not pinned by its digest, name@sha256: and 64 lower-case hexadecimal digits, with no tag
```

Before its first claim, `qory run pool` checks that a container on the engine's default
bridge network cannot reach `169.254.169.254` or `fd00:ec2::254`, the addresses of a cloud
metadata service. It runs one container, removed when it ends, from `wall.image` of the
runs' `forager.yaml`, on the default bridge network, as `wall.user`, with
`--cap-drop ALL`, `--security-opt no-new-privileges` and `--pull never`, and its
`docker` gets an empty `HOME`, as a run's does. The container runs the check with qory's
Linux build, mounted read-only: `wall.helper`, or this qory on Linux. `wall.image` needs no
program for the check. The container
tries a TCP connection to `169.254.169.254:80` and one to `[fd00:ec2::254]:80`, and gives
up each after 2 seconds. The connection to `[fd00:ec2::254]:80` can succeed only when the
Docker daemon enables IPv6 on the default bridge network; without IPv6, it fails whatever
the host's rules are. If either connection succeeds within its 2 seconds, the pool exits 1
and claims no run:

```text
drop 169.254.169.254 and fd00:ec2::254 in the raw table before Docker starts: a container on the default bridge network connected to 169.254.169.254:80, the cloud metadata service, so the pool claims no run
```

Add these rules on the host before Docker starts, such as from a unit that runs before
`docker.service`:

```sh
iptables -w -t raw -I PREROUTING -d 169.254.169.254 -j DROP
iptables -w -t raw -I OUTPUT -d 169.254.169.254 -j DROP
ip6tables -w -t raw -I PREROUTING -d fd00:ec2::254 -j DROP
ip6tables -w -t raw -I OUTPUT -d fd00:ec2::254 -j DROP
```

The raw table runs before the nat and filter rules that Docker writes. The PREROUTING
rules match the packets that arrive from containers on a Docker bridge, and the OUTPUT
rules match the packets that the host's processes send. The check runs once Docker runs,
so it does not show whether the rules were in place before Docker started.

If the check cannot run, the pool exits 1 and claims no run, with one of these errors:

- `pull <wall.image> onto this machine, and check that the container engine runs: the
  container that checks the cloud metadata service exited <status>: <docker's last
  line>`. The check never pulls the image, so pull `wall.image` before the pool starts.
- `install <program>, or set wall.command in the runs' forager.yaml: the start of
  <program> for the check of the cloud metadata service failed: <error>`, where
  `<program>` is `wall.command`, or `docker` when that is not set.
- `check that the container engine runs: the check of the cloud metadata service did not
  end within 2m0s`.
- `set wall.helper in the runs' forager.yaml to a path with no comma or quote: qory's
  Linux build <wall.helper> holds a comma or a quote and cannot be mounted`.
- `<wall.helper> is an earlier release of qory; set wall.helper to the Linux build of this
  qory`.

If the pool runs on a system other than Linux and the runs' `forager.yaml` sets no
`wall.helper`, the pool exits 2 before the check, with the error a run gets: `the container
runs qory's Linux build as its relay, its hook forwarder and what starts nested Docker, and
this is the <system> build; set wall.helper in forager.yaml to the Linux one`.

#### What the runs of a pool share

The runs of a pool on one machine share these:

- **The kernel and the Docker engine.** Every run's containers, and the nested Docker
  inside a container of an image with `docker: true`, run on this machine's kernel and its Docker engine. An
  escape from a container to the kernel or to the engine reaches every run on the
  machine.
- **The user.** Every run's `qory run` runs as the user the pool runs as, with a separate
  `HOME`, `home-user/` of the run's folder under `pool/runs/<dispatch id>`. Every session
  of a run runs in its container as `wall.user`.
- **The machine's resources.** With `pool.runs` above 1, runs at the same time share the
  processors, memory, disk and network bandwidth. `wall.pids_limit` and `wall.memory`
  limit the processes and memory of the container each session of a run runs in. No
  setting limits a run's disk or bandwidth, or the size of a run's nested Docker.

The runs of a pool share none of these:

- **The run's folder**: its checkout, state, harness home and `HOME`. The pool removes the
  folder when the run ends.
- **A registry login.** No run reads `~/.docker/config.json` of the user the pool runs
  as. When the run's policy has a credential for a registry, the run's gateway sets it on
  the requests the credential covers.
- **A run's nested Docker**: its images, its build cache and its containers. They go with
  the wall when the run closes, and this machine's Docker engine holds none of them.

A run whose image sets `docker: true`, or that builds its target's image and so opens in
the image of `wall.prebuild_image`, needs Docker Engine 28 or later and a runtime for
nested Docker: [Sysbox](https://github.com/nestybox/sysbox), which runs on Linux only, or
`runc` where the pool and its Docker engine run in a pod with `hostUsers: false` (see
[Nested Docker](#nested-docker)). Under `runc`, whoever writes an image can take the keys
of the pool's other runs too. A pool whose runs use no such image needs no Sysbox.

### A machine with a separate access key, behind a gateway

A machine that holds its node's access key, and reaches Qory Apiary only through a
gateway, names that gateway in `gateway.server.via`. qory then registers each run itself,
through the gateway, and the run goes through the gateway its run key names, as a run its
starter registered does. Such a machine holds an access key, so it runs walled only: an
unwalled run is refused, `key_needs_wall`.

```yaml
# ~/.config/qory/forager.yaml, on a machine with a separate access key, behind a gateway
apiVersion: qory.dev/v1alpha1
gateway:
  server:
    url: https://apiary.example
    access_key_id: ak_0123456789abcdef
    apiary_public_key:
      - {alg: ed25519, public_key: mptNqtgGKgLhLZxmOGfpBQkdeBNH7QN3Qs9ETNumy8Q}
    via:                                   # optional: reach the server through this gateway
      url: https://gateway.example:8443
      ca_file: gateway-ca.pem              # optional
      certificate_sha256: 47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=   # optional
wall:
  adapter: docker
  image: qory-agent
```

| Key | What it is |
|---|---|
| `gateway.server.via` | The gateway this machine reaches the server through. Without it, the server is reached directly. |
| `gateway.server.via.url` | The gateway: an https URL of a host and an optional port, with nothing after. Required in `gateway.server.via`. |
| `gateway.server.via.ca_file` | A PEM file of the authorities the gateway's certificate chains to, in place of the system's roots. qory reads it relative to forager.yaml's directory, unless it is absolute. |
| `gateway.server.via.certificate_sha256` | Optional: the SHA-256 of the gateway certificate's public key, in standard base64. With it, only a certificate with that key is accepted, and its chain is still checked. |

`qory config` lists each value; without `gateway.server.via` it shows
`gateway.server.via.url  (none: the server is reached directly)  default`.

Enrol the machine's access key through the gateway with `--via`:

```sh
qory access-key enrol --via https://gateway.example:8443 https://apiary.example qecn_…
```

The enrolment goes through the gateway, and enrol writes `gateway.server.via` beside the key:
`wrote gateway.server.url, gateway.server.access_key_id, gateway.server.apiary_public_key
and gateway.server.via.url to <path>`. `--via-ca-file` and `--via-certificate-sha256` write
`ca_file`, as an absolute path, and `certificate_sha256`, and the line names each one written,
such as `wrote gateway.server.url, gateway.server.access_key_id,
gateway.server.apiary_public_key, gateway.server.via.url and gateway.server.via.ca_file to
<path>`. Without `--via`, enrol, `--replace` included, goes through the gateway
`gateway.server.via` names, when the file names one.

Each run reads the server's configuration through the gateway, prints `qory run: node <id>,
instance <id>`, and registers with its labels, the checkout's forge and repository among
them, and what it is about. The server's answer carries the run key. qory keeps it in
`run-keys/<run-id>` beside `forager.yaml`, mode 0600, in a directory of mode 0700: outside
the run's record, and out of every wall's mounts. Then it says `qory run: through the
gateway <host>, run <id>`. qory removes the kept key once nothing of the run is left to
send, or once the gateway says the run has ended; until then, `qory run resend <run-id>`
reads it from there, with no `QORY_RUN_KEY`. A run key that cannot be kept stops the run:
`the run <id> is registered, and its run key could not be kept beside forager.yaml, so the
run does not start: <err>`.

Such a machine starts no gateway itself, so the rest of the `gateway` section does
nothing there: `qory run` refuses each key of it beside `gateway.server`, such as
`gateway.egress`, `gateway.credentials`, `gateway.integrations`, `gateway.listen` and
`gateway.tls`, before anything starts or registers, exit 2, one line per key in
alphabetical order: `<file>: gateway.<key> does nothing on this machine: gateway.server.via
sends its runs through a gateway, which holds their policy, credentials, tools and
integrations; remove gateway.<key>, or remove gateway.server.via`. `qory run --local`
starts a gateway itself, which reads their policy, credentials, tools and integrations, so
it is not refused.

When the server refuses the registration, qory says what the refusal means and what to do,
then Forager's words and the code:

| Code | What it means |
| --- | --- |
| `node_is_direct` | this machine's node is set to "Direct", and `gateway.server.via` names a gateway: remove `gateway.server.via`, or choose a gateway for the node in Qory Apiary |
| `node_uses_gateway` | on a machine without `gateway.server.via`: this machine's node goes through a gateway; set `gateway.server.via.url` to the gateway's address, or set the node to "Direct" in Qory Apiary |
| `no_default_gateway`, `gateway_not_serving`, `gateway_without_key` | as for [`qory run register`](#for-a-starter), said of this machine's node |

### What is refused

Before the agent starts, `qory run` given a run key stops the run with one of these errors:

- `--local runs with a gateway the run starts itself and no server, and a run key is given, by
  QORY_RUN_KEY, --run-key-fd or --run-code-file: the run goes through the gateway that its
  run key points to; give no run key to run --local`
- `--policy is a run's policy file for a gateway the run starts itself, and a run key is
  given, by QORY_RUN_KEY, --run-key-fd or --run-code-file: the gateway that its run key
  points to takes the run's policy from the server`
- `<file> exists, and a run key is given, by QORY_RUN_KEY, --run-key-fd or --run-code-file:
  a machine whose runs a starter registers holds no access key; remove the file`, for
  `access-key-secret` or a key file beside it
- `<variable> is set, and a run key is given, by QORY_RUN_KEY, --run-key-fd or
  --run-code-file: a machine whose runs a starter registers holds no access key; unset
  <variable>`, for `QORY_ACCESS_KEY_ID`, `QORY_ACCESS_KEY_SECRET` and
  `QORY_APIARY_PUBLIC_KEY`
- `--access-key-secret-fd and a run key are both given: a machine whose runs a starter
  registers holds no access key; leave out --access-key-secret-fd`
- `<file>: gateway: a run key is given, by QORY_RUN_KEY, --run-key-fd or --run-code-file, so
  the run goes through the gateway that its run key points to, which holds the server, the
  policy, the credentials and the tools, and this machine runs no gateway: remove the
  gateway section, or give no run key`
- `--label`, `--kind`, `--title`, `--subject` and `--details`, as [The run key](#the-run-key)
  says
- an unwalled run with `QORY_RUN_KEY` set, `run_key_needs_wall`
- `remove <variable> from --env: a walled run given a run key takes the model's credential
  only through the gateway`, or `remove <variable> from wall.env in forager.yaml: ...`, for
  a variable the runtime reads its model key from: `ANTHROPIC_API_KEY`,
  `CLAUDE_CODE_OAUTH_TOKEN` and `ANTHROPIC_AUTH_TOKEN` for Claude Code
- `remove <variable> from --env: a walled run given a run key takes a forge token only
  through the gateway`, or `remove <variable> from wall.env in forager.yaml: ...`, for a
  forge token's variable of Forager's deny list, such as `GH_TOKEN`, `GITHUB_TOKEN`,
  `GITLAB_TOKEN` or `BITBUCKET_TOKEN`
- each of these two also for the variable after `AGENT_`, such as `AGENT_GH_TOKEN`, with the
  name as given in the line. When Forager's deny list lists the variable, as it lists
  `GH_TOKEN` and `ANTHROPIC_API_KEY`, any walled run refuses the name first, with the line
  of [The agent's variables and the
  setup's](#the-agents-variables-and-the-setups)
- `--run-key-fd <n>: the standard output and error carry no run key; name 0 for stdin, or
  a descriptor of 3 or above`, `--run-key-fd <n>: more than a run key`, and `--run-key-fd
  <n>: <err>` for a descriptor qory cannot read

A machine with a separate access key, behind a gateway, registers each run itself, so a run key given to
it is refused by the same lines.

A run that ended before its runtime started says `✗ the run did not start: it has ended
already`.

### How a run ends there

The run's starter ends the run with `qory run end` while it runs, with an outcome and a
reason, or with neither:

```sh
qory run end "$run_id" --outcome completed --reason all_checks_passed
qory run end "$run_id" --outcome failed --reason checks_failed
qory run end "$run_id"                                   # cancelled, with no outcome given
```

`--outcome` is `completed`, `failed` or `cancelled`. `--reason` is a code of yours, such as
`checks_failed`: a lower-case letter, then lower-case letters, digits and `_`, at most 64,
and none of Forager's reasons. A starter cannot set six more reasons, which Qory Apiary
drops from a starter's outcome, so qory refuses them too: `image_missing`,
`image_access_denied`, `image_rate_limited`, `image_registry_unreachable`, `released` and
`cancelled_by_member`. qory refuses a reason that contains an access key secret, a run key,
a run code or an enrolment code before it sends anything.
`--reason` needs `--outcome`. The request is signed with the
access key of the node pool that registered the run, read as `qory run register` reads it,
and goes through `gateway.server.via` when that is set. The server records the outcome, and
a run that is still running ends: its runtime is stopped. A run has one outcome: the same
one again gets the same answer, and a different one is refused. qory says what the server
records:

```text
qory run end: node np_f1xt0re000000000, instance 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d
✓ the server records the run 0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d as completed: all checks passed
```

Without `--outcome`, it says `as cancelled, with no outcome given`. A gateway's access key
is refused before anything is sent: `this access key is a gateway's, and a gateway gives no
run's outcome: use the key of the node pool that registered the run`. When the server
refuses, qory says:

- `the run <id> has another outcome already, and a run has one`, then Forager's line with
  `outcome_given`;
- `the server knows no run <id> of this key's node: it registered none of that id, or no
  longer keeps its record`, for a run the server does not know;
- `an answer of the server does not verify under the pinned apiary_public_key, so qory
  cannot tell whether the outcome was recorded: check gateway.server.url and the pin, then
  run the same command again`.

On the runner, `qory run` says the outcome, then the reason: the starter's as it gave it,
with spaces for underscores. The exit status is 0 when the run completed, and 1 otherwise:

- `✓ the run completed: all checks passed, and <runtime> was stopped`;
- `✗ the run failed: <reason>, and <runtime> was stopped`;
- `✗ the run was cancelled: <reason>, and <runtime> was stopped`;
- without a reason, `: <reason>` is left out, such as `✓ the run completed, and
  <runtime> was stopped`;
- without an outcome, `✗ the run was cancelled, with no outcome given, and <runtime> was
  stopped`.

### Resending through the gateway

`qory run resend <run-id>` sends the gateway what it did not accept of the run's record:
after a session that died, or a gateway that was out of reach. It reaches the gateway with
the run's run key: from `--run-key-fd` or `QORY_RUN_KEY`, else, on a machine that
registered the run itself, the run key qory kept for it. `QORY_RUN_KEY` needs no wall here:
resend starts no agent. The run directory records what the gateway accepted, and only the
rest is sent. It doesn't close the record: the gateway ends a run whose session it lost. It
removes the containers and networks the run's wall left, as without a gateway.

- `<n> events were accepted; nothing is left to send to the gateway`: exit 0.
- `the gateway never opened run <id>, so there is nothing to send; its record stays in
  <dir>`: exit 0, for a run the gateway never opened, one it refused at its start, say.
- `<n> events were accepted and <m> were not; <dir>/undelivered contains them`: the
  gateway didn't accept them within `--wait`.
- `the run has ended (<outcome>[: <reason>]), so no more of its events are taken; they
  stay in <dir>`, such as `the run has ended (completed: all checks passed), so no more
  of its events are taken; they stay in <dir>`: the outcome is `completed`, `failed`,
  `cancelled`, `stopped` or `lost`, and the reason is said as `qory run` says it.

Each but the first two is exit 1, and the events stay in the run directory. Without a run
key, Forager says `resend <dir>: the run key is needed to send to its gateway; set
QORY_RUN_KEY`, exit 2. A run that started its gateway itself on this machine is refused with a run
key given: `the run <id> started its gateway itself on this machine, so its
record goes to the server, not to a gateway: resend it without a run key`. With
`gateway.server.via` set, such a run is refused too: qory sends a record to the server
through no gateway, so resend it with a `forager.yaml` without `gateway.server.via`.

## Runs started by another system

A system that starts runs sets their id and labels, and says what each is
about. Start these runs with a wall: see [When to run without a
wall](#when-to-run-without-a-wall).

The system passes each run its policy:

```sh
qory run --run-id "$uuid" --label job=1234 --label issue=77 \
  --policy /etc/qory/policy.yaml --timeout 5h30m --stop-grace 30s -- -p "$prompt"
```

- `--run-id` is a new UUID, in lower case, for each attempt, a retry included. A caller
  that has only a key from its system for the work, such as `job` here, passes it as a
  label, never as the run id.
- The labels go into `dev.qory.run.started`, and into the run's registration.
  There, a server ties the run to records it keeps and chooses its policy.

Two labels come from the checkout's origin remote, unless `--label` sets them:

| Label        | Value                                                    | For `git@github.com:acme/shop.git` |
| ------------ | -------------------------------------------------------- | ---------------------------------- |
| `forge`      | the remote's host                                        | `github.com`                       |
| `repository` | the remote's path, without the leading slash and `.git`  | `acme/shop`                        |

A checkout with no remote, or with a remote on this machine, has neither label.

### What a run is about

Labels identify a run to a system. Four flags describe it to the people who read its
record:

```sh
qory run --kind review --title "Review the parser change" \
  --subject type=ticket,ref=7,url=https://tickets.example.com/7 \
  --subject "type=ticket,ref=8,title=Parser drops the last line, sometimes" \
  --details details.json -- -p "$prompt"
```

| Flag        | What it is                                               | At most                             |
| ----------- | -------------------------------------------------------- | ----------------------------------- |
| `--kind`    | what kind of run it is, a word of yours such as `review` | 64 bytes                            |
| `--title`   | the run's title                                          | 256 bytes                           |
| `--subject` | what the run works on; repeatable                        | 16 subjects                         |
| `--details` | a JSON object of yours, from a file or stdin             | 8192 bytes compacted, 4 levels deep |

Each is optional. An empty `--kind`, `--title` or `--details` is none. They go into
`about` on `dev.qory.run.started`, and no other event repeats them. The run's
registration carries them too, but a server never chooses the run's policy by them. qory
reads none of them from the checkout or the environment: the run carries what the flags
say.

A subject is `type=<type>,ref=<ref>`, then `url=<url>` and `title=<title>` when you have
them:

- `type`: a word or words of yours, such as `ticket` or `change request`: `a-z` and `0-9`,
  each word joined to the next by one space, `_`, `.` or `-`, at most 64 bytes. Quote a
  type with a space: `--subject "type=change request,ref=42"`.
- `ref`: what the subject is called where it lives, such as `7`. 1 to 256 bytes.
- `url`: an absolute `http` or `https` URL without a user name or password, at most 2048
  bytes. Write a comma in it as `%2C`.
- `title`: at most 256 bytes. It takes the rest of the value, commas and `=` included, so
  it comes last, and a script passes a title as it is:
  `--subject "type=ticket,ref=$number,title=$title"`.

No two subjects have the same type and ref.

`--details` reads the file it names, relative to the working directory, or stdin for `-`.
It holds one JSON object: at most 8192 bytes once compacted, where `<`, `>` and `&` count
six bytes each, keys of 1 to 64 bytes, and at most 4 levels deep, the object itself the
first; an array is a level too. `{}` is no details. With `-`, qory reads stdin to its end
before the agent starts, so the agent's stdin is empty; at a terminal, `-` is refused.

Text in all four is UTF-8 without control characters. A value outside these limits is an
input error, exit status 2, and the run does not start. The run above starts with:

```json
"about": {
  "kind": "review",
  "title": "Review the parser change",
  "subjects": [
    {"type": "ticket", "ref": "7", "url": "https://tickets.example.com/7"},
    {"type": "ticket", "ref": "8", "title": "Parser drops the last line, sometimes"}
  ],
  "details": {"queue": "nightly", "attempt": 2}
}
```

### A run's policy file

`--policy` passes one run's policy file. It is in the Forager contract's format. Keep it
outside the checkout. It suits a machine that serves runs of different kinds.

It only narrows. `gateway.egress` of the machine's `forager.yaml` decides how:

| `gateway.egress` in `forager.yaml` | What the run reaches                            |
| ---------------------------------- | ----------------------------------------------- |
| mode `enforce`                     | the policy file's hosts that the section covers |
| mode `observe`, or no section      | the policy file, as it is                       |

The `deny` lists of both apply either way.

With a server, `--policy` is refused unless `--local` is given. `gateway.egress` of
`forager.yaml` narrows the `security_policy` of the server's run configuration:

- The mode is `enforce` when either side sets it.
- Under `enforce`, a host passes only when the allow list of every side under `enforce`
  covers it.
- A host either side's `deny` covers is denied, in either mode.

`--local` keeps `--policy`, and the server is not contacted.

`gateway.egress.paths` lists the paths a run may request on a host, as a policy's
`egress.paths`. They apply to every run on the machine. With no server and no `--policy`,
they are the run's path rules. A run's policy from `--policy` or from the server keeps its
path rules, and a request to a host either side lists must match an entry of each side
that lists it; the run's mode decides what a miss does. Path rules need the proxy to read
the requests, so with `gateway.egress.paths` set, qory needs a wall on the machine.

The access key's secret stays Forager's: see [The access key and the
instance](#the-access-key-and-the-instance).

## Commands of a work item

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
In a run that cannot write its checkout, such as a [read run](#read-workflows), it is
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

### Hidden characters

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
  before the session (see [The steps before the session](#the-steps-before-the-session)),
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

### Clone a destination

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

### The full suite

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
session](#a-reading-session-in-a-run-that-writes) does not change it: the session after it has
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
   run: the script writes `skipped` to `.git/qory-suite/status` and exits 0 (see [A fault file of the harness](#a-fault-file-of-the-harness)). In a run
   where qory reads no fault file, the file changes nothing for the suite.
2. When git cannot read HEAD, or HEAD has no commit but the session started at one, it prints
   `qory: git could not read HEAD of the workspace.` and git's error, then exits 72.
3. When HEAD is the tested commit or the start commit (or has no commit and the session
   started at none), it writes `skipped` to `.git/qory-suite/status`
   and exits 0. The tested commit is the commit of the marker line of the run's last suite,
   when that suite has a suite result file, and no commit otherwise. The suite is `skipped`:
   it runs no command, qory posts no verdict and no finding, only the base of a run
   that sends one (see [The findings of a run](#the-findings-of-a-run)), and prints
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
start and does not cover the after step (see [Time limits](#time-limits)), so a run can last that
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
file of the harness](#a-fault-file-of-the-harness)). So does a run in which any suite of a
change request folder has such a cause.

A session that left a fault file in the outbox gets no after step, no suite line and no suite
verdict (see [A fault file of the harness](#a-fault-file-of-the-harness)).

An `escalate` has no `go_back` point: in each `escalate` that qory posts with the agent's
points, a `go_back` point has the action `run_again`, with its `text` and `fix`. A point
with an action that the verdict format does not define stays as it is.

A session that did not succeed posts nothing for a cause found at the launch.

A red suite does not end the run `failed` and does not change its exit status. In a run whose
documents set `shared_run`, qory sends the next-session request once the verdict is posted and
the push step passed (see [A run of several sessions](#a-run-of-several-sessions)); otherwise
the run closes as its session did, and the verdict starts the next round in Qory Apiary. If
qory cannot post the verdict, it closes the run `failed` and exits 1, so a verdict of `passed`
that the agent posted does not stand over a suite that did not pass. A call to the run API in
this step that fails, such as the post or the read of the agent's verdict, closes the run with
the end code `run_api_failed`. A post that a stop or a time limit cuts closes the run with no
end code. A stop of `qory run` that cuts the step posts the finding `suite` of the run's findings
with one request that has 5 seconds, which cover its GET of the findings and its POST
together, then the red verdict with the point `The full suite did not finish: the run was
stopped.` with a second request that has 5 seconds. A run with findings sends the
verdict from the findings instead, see [The findings of a run](#the-findings-of-a-run). qory closes the run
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

### Hooks between sessions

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
  limit of 30 minutes (see [Time limits](#time-limits)): a hook that runs at that limit is
  stopped and red, `it ran past the setup's limit`, and the run ends. Such a hook and a
  setup command in the setup container store nothing in Qory Apiary: no session runs yet, and Forager answers
  each request to the run API that no running session sent with 403
  `run_api_no_session`. The pushes from the session are checked as before.
- the records of the start hooks that ran at session 1 for a later workflow are not session 1's:
  they change no verdict of session 1. A later session whose answer names that workflow takes
  them as its own, so a red required one changes its verdict, and its `inputs.json` lists them
  in `qory.start_hooks` (see [What the run takes from the
  response](#what-the-run-takes-from-the-response)).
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
harness](#a-fault-file-of-the-harness)). A red hook, such as a program that exits 1, changes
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

#### Agent hooks

An agent hook (`agent` in place of `run`) runs as a session of the run. Every `review` hook is an
agent hook. The compose refuses an agent hook at a start point.

At a point with `at: end`, the hook runs after the session's agent exited and the suite's verdict
is posted. It runs in the order of the session's end hooks, before the hooks' verdict and the
push step. Its session:

- takes the next session number, see [A run of several sessions](#a-run-of-several-sessions);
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
run](#the-findings-of-a-run)). When qory has no report of the hook to use, such as when the hook
did not run or wrote none, it raises a blocking finding by `hook-<index>-run`, or repeats the open
one. That finding is not in the agent's `previous_findings`, and the hook's next valid report
closes it.

#### The notes of enrich hooks

An enrich hook writes notes in Markdown for the agents that start after it. A program hook
writes them to the path in `QORY_HOOK_NOTES`, in a folder outside the checkout. An agent hook
writes them to the path in `qory.hook_session.notes`. qory copies a notes file that is not empty
beside every `inputs.json` that it writes later in the run, as `hook-notes/<session>-<index>.md`,
where `<session>` is the number of the session the hook ran at. It lists the copies in
`qory.hook_notes`, `[{point, hook, file}]`, with `file` relative to the folder of that
`inputs.json`. A later agent hook at the same session's end gets the notes too. qory copies no
link and no file over 1 MiB; `notes_skipped` in the hook's record gives the reason, such as `The
notes file is larger than 1 MiB, so no agent gets it.`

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
in [Through a separate gateway](#through-a-separate-gateway), on a machine that holds no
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
An [integration](#integrations) is an adapter that describes itself.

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
setup's](#the-agents-variables-and-the-setups)). A run given a run key refuses the variable
under either name: it takes the credential only through the gateway its run key names. See
[What is refused](#what-is-refused).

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
[Through a separate gateway](#through-a-separate-gateway). The default is `false`.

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

## Tools the agent reaches

A **tool** is a program of yours that serves hosts, for what a run reaches that needs more
than a token in a header: a request signed with a key that stays outside the container, or
a service only this machine has. `forager.yaml` defines the tools the machine has, under
`gateway.tools`, each by its name. A run's policy selects among them by name, with an
argument, as it selects credentials. A policy defines no tool.

```yaml
# ~/.config/qory/forager.yaml
gateway:
  tools:
    files:
      command: [/opt/tools/files, --prefix, "${argument}"]
      argument: '[a-z0-9-]+/[a-z0-9-]+'
      serves: [files.tools.internal]
```

```yaml
# the run's policy, passed with --policy
version: 1
egress:
  mode: enforce
  allow: [files.tools.internal]
tools:
  - {name: files, argument: acme/shop}
```

- `command` is the program, by its absolute path, and its arguments. The gateway puts the
  policy's argument where an argument says `${argument}`.
- `argument` is the pattern the policy's argument must match whole. Without it, a policy
  passes none.
- `serves` are the hosts whose requests go to the tool, at least one. A host need not
  exist: the proxy never dials it, so a name under `.internal` serves.
- Each of `placeholders` is a variable that holds a placeholder inside the container.

How it works:

- Before the agent starts, Forager's gateway starts each tool the policy selects, outside
  the container. The tool listens on the Unix socket `QORY_TOOL_LISTEN` names.
- The proxy ends the container's TLS for the hosts the tool serves, decides the host and
  the path by the policy, and hands the tool each request it allows.
- The record lists each request the proxy hands to a tool in `dev.qory.run.egress`, with
  `tool`, the tool's name.

If the policy selects a tool, qory needs a wall, or the run does not start. Under
`enforce`, the run's allow list must cover each host the tool serves, or the run does not
start.

With a server, the server's run configuration selects the tools: through a server, a tool
is reached only once the server's run configuration selects it. Until then, a run reaches a
tool through `--policy`, on a machine without a server or with `--local`.

`qory config` lists each tool by its program and the hosts it serves. What a tool receives
is in the [Forager
contract](https://github.com/qoryai/forager/blob/v0.7.0/contracts/forager/v1/README.md#tools).

## Integrations

An **integration** is a program that connects a run to an outside system, and describes
itself. It gives a run a credential through its credential role: a token minted for the
run, which the agent must not hold. The program runs on your machine, outside the wall.
The agent never holds its secrets, or the token it mints.

- Qory publishes integrations, each in a separate repository, such as
  [`qory-github`](https://github.com/qoryai/qory-github/tree/v0.2.0). Its integration
  is named `github`.
- A program of yours starts from the
  [integration template](https://github.com/qoryai/integration-template/tree/v0.1.0).

Both are declared and checked the same way. The rules a program follows are the
[integration
contract](https://github.com/qoryai/integrations/tree/b5ae1a43582ee58a490f17edb0fce2e4c19a6c6d/contracts/integration/v1).

Declare an integration in `forager.yaml`, under `gateway.integrations`, with its `program`
and its `settings`. A run's policy selects its credential by the key, as
`{name: github, argument: acme/shop}`. Before the run, `qory` runs `<program> describe`.

### What an integration describes

`<program> describe` prints the integration's description: one JSON document. It takes
no settings and reaches no network.

| Field | What it is |
|---|---|
| `name` | the integration's name, such as `github`: the key a machine declares it under, unless the machine chooses another |
| `title`, `description` | text for a listing or a form |
| `program_version` | the program's version, a string. `qory run` and `qory config` show it |
| `settings` | a JSON Schema, draft 2020-12, of the settings the program takes. A property marked `writeOnly` is a secret: `qory` refuses its value, and takes `<name>_file` in its place, the path of a file that holds it |
| `roles` | the roles it plays, each under its role's name, such as `credential`. `qory` expands the `credential` role and leaves the others as they are. An integration that plays no role `qory` expands is refused |

The **credential** role mints or fetches a token for the run's argument. `argument`,
required, is the RE2 pattern the policy's argument must match whole. `hosts` are the most
hosts the token may be set on.

The description of `github`, shortened. Its argument is one repository or several of one
owner, separated by commas:

```json
{"version": 1, "name": "github", "title": "GitHub", "program_version": "0.2.0",
 "settings": {"type": "object", "additionalProperties": false, "required": ["app_id"],
   "properties": {
     "app_id": {"title": "App id", "type": ["integer", "string"]},
     "private_key": {"title": "Private key", "type": "string", "writeOnly": true},
     "private_key_file": {"title": "Private key file", "type": "string"},
     "permissions": {"title": "Permissions", "type": "object",
                     "additionalProperties": {"enum": ["read", "write"]}}}},
 "roles": {"credential": {"argument": "[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}(,[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})*",
                          "hosts": ["github.com", "api.github.com"]}}}
```

### The integrations entry

`forager.yaml` lists the machine's integrations under `gateway.integrations`, each under a
key:

```yaml
# ~/.config/qory/forager.yaml
gateway:
  integrations:
    github:                                 # qory-github, found on the PATH
      settings:
        app_id: 123456
        private_key_file: /etc/qory/github-app.pem
        permissions: {contents: write}
    tracker:                                # a program of yours, by its path
      program: /opt/acme/bin/acme-tracker
      settings: {url: https://tracker.acme.example}
```

- The key is 1 to 64 of `a-z`, `0-9`, `_` and `-`, starting with a letter or a digit. It
  is the name of the credential the integration defines.
- `program` is the program's absolute path, or its name on the `PATH`. It is
  `qory-<key>` when absent.
- `settings` is the settings document. It is `{}` when absent.

Any other key of an entry is refused.

#### What `qory` does with a declaration

Before a run, `qory` runs `<program> describe`. The program prints:

- its description,
- the settings it takes, as a JSON Schema,
- the roles it plays.

`qory` checks the settings against that schema.

The credential role defines a credential. Its name is the declaration's key. It is as if
the file contained:

```yaml
gateway:
  credentials:
    github:
      adapter: [/usr/local/bin/qory-github, credential, --settings, '{"app_id":123456,"private_key_file":"/etc/qory/github-app.pem","permissions":{"contents":"write"}}', --, "${argument}"]
      argument: '[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}(,[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})*'
      hosts: [github.com, api.github.com]
```

A policy selects it by the key: `{name: github, argument: acme/shop}`.

#### Which program runs

- `program` sets the program's absolute path, or its name on the `PATH`.
- Without `program`, the program is `qory-<key>` on the `PATH`.
- On a machine whose `PATH` is not its owner's alone, set `program` to each program's
  absolute path.

`qory run` prints the program it found, and its version, on a separate line:

```
qory run: integration github: /usr/local/bin/qory-github 0.2.0
```

#### Where a program may live

`qory` runs only a program the run cannot write. The program must be:

- outside the checkout, and
- outside every mount the wall makes. A mount that is, contains or lies inside the
  program's directory stops the run, `mount_contains_forager_files`.

A mount that is or contains the file of a `<name>_file` setting, or a link on the way
to it, stops the run the same way, `mount_contains_forager_files`, for each integration
the run describes: the ones its policy selects, every one when a server supplies the
policy.

`qory` judges a program by where its links lead: a `program` that is a link is judged by
where it resolves.

The rule applies to each run as it starts. A program written into a directory while that
directory was mounted is judged by where it is, on every run that follows. So keep a
program's directory out of the mounts.

#### Who may own and write it

One rule covers:

- the resolved file,
- every directory above it, up to `/`,
- every directory above each link on the way.

The rule:

1. Root, or the user running `qory`, owns each of them. The same holds for each link on
   the way.
2. Other users may write none of them.
3. A group may write one when the group is root's (gid 0), `wheel` or `admin`. It may
   also when the group is the owner's primary group and has the owner's name.

A directory that root owns with the sticky bit set, such as `/tmp` or `/nix/store`, keeps
the rule. A default Homebrew install keeps it. So does a `~/go/bin` of a user's private
group.

#### Settings and secrets

The gateway hands the credential role its settings on its command line, and nothing on
standard input. It starts the role as:

```sh
<program> credential --settings <json> -- <argument>
```

- `<program>` is the program's absolute path, its links resolved.
- `<json>` is the integration's `settings` in `forager.yaml`, whole, as compact JSON in
  the file's order, every `$` written `\u0024`. It is `{}` when there are none.
- `--` is always there, with exactly one argument after it: the argument the run's
  policy gives the credential, the empty string when it gives none.
- Standard input is empty. The environment is the one `qory` runs in, without the
  access key's variables.

A command line is no place for a secret, so `qory` refuses a secret's value in the
settings before the run starts, and names the `<name>_file` to set in its place: the
path of a file that holds the secret, which the program reads itself.

The credential role of `github` above starts as:

```sh
/usr/local/bin/qory-github credential --settings '{"app_id":123456,"private_key_file":"/etc/qory/github-app.pem","permissions":{"contents":"write"}}' -- acme/shop
```

`qory` checks the settings against the description's schema before the run. The error
names the setting and the rule, never a value.

#### A name `gateway.credentials` defines too

A name `gateway.credentials` defines itself belongs to that section. Then:

- `qory run` and `qory config` print a separate line that says so, such as:

  ```
  qory run: forager.yaml: gateway.credentials.github defines the credential github, and gateway.integrations.github defines none
  ```

- `qory config` describes the integration and lists it as shadowed,
- a run leaves it undescribed.

#### Which integrations are described

- A run whose policy is on this machine describes the integrations its `credentials`
  select.
- A run whose policy the server supplies describes every one.
- `qory gateway` describes every one: Qory Apiary supplies every run's policy.
- `qory config` describes every integration, and lists what each defines.

### What stops a run

Each of these stops the run before the agent starts:

| Who checks | What stops the run |
|---|---|
| `qory` | the program is not found: an absolute `program` this user may not run, or a name that is not on the `PATH` |
| `qory` | the program is inside the checkout or a read-write mount of the wall, judged by where its links lead |
| `qory` | the program, a directory above it or a link on the way breaks [Who may own and write it](#who-may-own-and-write-it) |
| `qory` | `describe` does not answer within 10 seconds, fails, or prints a description the integration contract refuses |
| `qory` | the description refuses the settings, a secret's value among them |
| `qory` | the integration plays no role `qory` expands |
| Forager | the policy selects a credential the machine does not define |
| Forager | the policy's argument does not match the credential's `argument` whole |
| Forager | two credentials claim the same host and path, `credential_conflict` |
| Forager | under `enforce`, a host of a credential that the allow list does not cover |
| Forager | the adapter does not answer within a minute, fails, or prints a document the Forager contract refuses |
| Forager | the adapter's answer claims a host or a path above the entry's `hosts` and `paths` |
| Forager | the run passes a value for a placeholder, `placeholder_conflict` |

`qory run` prints why the run did not start. The
[Forager contract](https://github.com/qoryai/forager/tree/v0.7.0/contracts/forager/v1) has
every code.

### The credential role

The gateway starts `<program> credential --settings <json> -- <argument>` before the
agent, outside the wall, for each integration credential the run's policy selects. The
program answers with the token, its expiry, and how the token is set: the hosts, the
scheme and the paths. It may name placeholders.

- The token stays with the gateway. Its proxy sets it on the requests to the answer's
  hosts and paths.
- Each variable the answer names as a placeholder holds a placeholder inside the
  container, such as `GH_TOKEN` and `GITHUB_TOKEN` for `github`. So `git` and `gh` start,
  and send the placeholder. The proxy replaces it.
- Five minutes before the token expires, the gateway runs the role again. It also does
  when a host answers `401` to a request it set the token on, at most once every thirty
  seconds.
- A renewal that fails keeps the old token, and `qory run` prints
  `credential <name> was not renewed: …`.

Under `enforce`, a credential whose hosts the allow list does not cover stops the run
before it starts.

#### Paths

The answer's paths are where the token goes on its hosts. Under `enforce`, they are also
the run's whole reach on those hosts. The gateway refuses every other path there, another
organization's repository included.

`egress.paths` in a policy limits a host to paths as well, with or without a credential.

Under `enforce`:

- A path outside the answer's paths is refused.
- On a host with both the answer's paths and `egress.paths`, a path passes only when it
  matches both lists.

Under `observe`:

- A path outside the answer's paths is sent on without the token, and recorded.
- On a host with both lists, the rest is sent on and recorded. The token goes only where
  the answer's paths match.

In either mode, a path that could be read two ways is refused on these hosts, such as one
with an encoded slash.

### See an integration

`qory config` describes every integration, as a run does. An entry whose program does not
describe is an error. It lists:

- `gateway.integrations.<key>`: the program's path and its version, `<path> <version>`,
  with `, shadowed by gateway.credentials.<key>` when `gateway.credentials` defines the
  name too;
- `gateway.credentials.<key>`: `integration <key>`, for the credential the integration
  defines.

A run's record shows what each credential did:

- `dev.qory.run.policy_applied` lists under `credentials` each credential the run holds:
  its `name`, `hosts` and `scheme`, and its `argument` and `paths` when it has them. It
  never lists a token.
- `dev.qory.run.egress` names the `credential` whose token a request carried.

## Resending a run's record

`qory run resend <run-id>` sends a run's record to the server `forager.yaml` defines. It
is for a run whose Forager process died, or whose server was away. End a job with it, whatever
happened before it. Behind a gateway, it sends the record to that gateway, with the run key:
see [Resending through the gateway](#resending-through-the-gateway).

The run is selected by its id: its folder in this checkout's run records, as [The
record](#the-record) names it. The
server's configuration is fetched first, signed. It defines where the events go.

- The run directory records what the server accepted. Only the rest is sent, in order.
  Nothing the server accepted is sent again.
- A server may still see an event twice. It discards the copy by the event's id.
- After a Forager process that died, it first closes the record, unless the server never
  opened the run: `dev.qory.run.exited` with `reason: gateway_lost`, and it says `the
  record had no end, and now ends as lost: its end was never recorded`. It also removes
  the containers and networks the run's wall left.
- A run the server never opened, whose registration it never accepted, or a run that
  had no server, is sent nothing, and its record stays as it is: `the server never
  opened run <id>, so there is nothing to send; its record stays in <dir>`, exit 0.
- It refuses a run that is running.
- It keeps sending until the server accepts, or `--wait` is over. The wait is two
  minutes unless set.

The exit status is 0 when the server has everything, or never opened the run. It is 1
when events remain, or when the server said stop. Events the server did not accept within
`--wait` stay under the run directory's `undelivered`; after the server's stop, they stay
in the run directory.

The formats are in the
[Forager contract](https://github.com/qoryai/forager/tree/v0.7.0/contracts/forager/v1).

## The wall

The proxy sees only programs that honour it. A **wall** makes the rest fail.

Turn it on with a `wall` section, or with `--wall docker --image <image>` for one run.
`--wall none` runs one run without the section's wall; on a machine that holds an access
key, such a run is refused (see [An access key needs a wall](#an-access-key-needs-a-wall)).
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
  variables and the setup's](#the-agents-variables-and-the-setups).
- Forager, the policy, the record, the access key's secret and the run key stay outside.

Behind a wall, qory must run as an ordinary user whose uid is the wall user's uid. Run
qory as a dedicated user, and set `wall.user` in forager.yaml to its uid:gid or leave it
empty. `wall.user` is numeric, `<uid>` or `<uid>:<gid>`: a name, or any other value, stops
the run. A walled run that this rule stops closes `failed` with `machine_setup_invalid` before
any container starts. With `<uid>:<gid>`, an image whose `/etc/passwd` has no line for that
uid needs none: the agent's container, the setup container and the step containers find
the user and its group under the name `qory`, so `whoami`, `git` and `ssh` work.

A wall needs the `docker` command, and an engine behind it. It also needs an image that
contains the runtime: Qory's, or yours FROM it. See [Qory's images](#qorys-images).
`wall.images` defines several, and a run's policy selects one: see [The agent's
images](#the-agents-images).

What to know:

- **The model key.** `wall.env` and `--env` do not pass it to the agent: Forager's deny
  list leaves out the value of its variable, and qory refuses the variable after `AGENT_`.
  With a run key, a run that passes it does not start: see [What is
  refused](#what-is-refused).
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
  its Codex home: see [Codex behind a wall](#codex-behind-a-wall). `--mount <path>[:ro]` or `wall.mounts` shows it another one, at the same path as on your machine, such as a
  sibling checkout the session reads. A socket is never mounted. A read-write mount stops
  a run that works in a copy: see [A run that may write works in a
  copy](#a-run-that-may-write-works-in-a-copy). A read-write mount that
  is or contains your home folder or qory's state directory stops any run first, as [The
  record](#the-record) describes. A mount is refused before the agent starts,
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

### Claude Code behind a wall

Every walled run of Claude Code, a person's run and a run given a run key, starts Claude
Code on an empty configuration folder. `CLAUDE_CONFIG_DIR` is `/tmp/qory-agent-home` in
the container, an empty folder of mode 0700 that qory makes after the commands the
repository's configuration runs, last before Claude Code starts; the run is refused when
anything is at that path then. A `CLAUDE_CONFIG_DIR` in `harness.launch.claude.env` does
not apply behind a wall: qory sets `/tmp/qory-agent-home` in its place. Without a wall, the
value in `harness.launch.claude.env` applies as before.

When `ANTHROPIC_API_KEY` is the gateway's placeholder, qory then writes
`/tmp/qory-agent-home/.claude.json` with Claude Code's approval of that placeholder and
nothing else, mode 0600, so an interactive Claude Code starts without asking you to approve
the key. With any other key, or none, qory writes no file there.

When Forager binds the run's transcript folder at `~/.claude/projects` in the container,
qory then makes `/tmp/qory-agent-home/projects` a symbolic link to it: Claude Code writes
its transcripts into that folder of the run directory, Forager sends them to Qory
Apiary, and a continuation of a run that ended `paused` resumes from them. Without the
bind, qory makes no link, and the transcripts stay in the container.

With the link, Claude Code would refuse the agent the files it saves long tool results in,
which are beside the transcripts. So qory makes the folder of this session's results before
Claude Code starts, and starts it with `--add-dir` for that folder, and with `--session-id`
and a new id unless the launch has `--resume` or `--session-id`. The agent and its subagents
read the results there. In a session that asks for no approvals, such as one that only reads
the checkout, the transcripts and the results of other sessions stay refused.

The empty folder holds no login, so keep the model key outside: see [The model
key](#the-model-key). `HOME` stays the image's, and Claude Code reads nothing from
`~/.claude` or `~/.claude.json` there. Claude Code starts through qory, which removes the
image's values of the variables named `QORY_*`, `MCP_*` and `OTEL_*`, and those named with a
prefix of the descriptor of the session's runtime, its `env_prefixes`: `ANTHROPIC_*` and
`CLAUDE_*` for Claude Code. It also removes the values of the variables that descriptor
denies, its `secrets.denies`, such as `BUN_OPTIONS`, of `NODE_OPTIONS`, `NODE_PATH`,
`LD_PRELOAD`, `LD_AUDIT`, `BASH_ENV` and `ENV`, of `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`
and `ALL_PROXY` in either case, of `SSL_CERT_DIR`, and of each variable that points a
program at the authorities it trusts, those of `wall.ca_env` and `wall.ca_trust`
included: see [TLS on credential hosts](#tls-on-credential-hosts). The values Forager,
the wall and the server set for the run stay, and so does a value of a variable with one
of those prefixes that is the gateway's placeholder. A machine's descriptor of the
runtime, `~/.config/qory/runtimes/<runtime>.yaml`, counts in place of Forager's. The run
also stops when the image has a folder of that descriptor's `system_config`,
`/etc/claude-code` for Claude Code, where Claude Code reads settings that apply over a
user's.

[The build of the target's image](#the-build-of-the-targets-image) checks the image for the
runtime of the run's first session, by the same descriptor. It stops on an image or a
development container configuration that sets a variable with one of those prefixes or
names, except the proxy and certificate variables, and on an image with a folder of that
descriptor's `system_config`. An environment image that a later run starts from is checked
again for that run's runtime: an image a run of Claude Code built is refused for a run of
Codex when it sets a `CODEX_*` variable.

These checks guard against what the image and the repository's files leave in place, not
against a repository that acts against them: see [The run key](#the-run-key).

### Codex behind a wall

Every walled Codex run starts Codex on a new home. `CODEX_HOME` is
`/var/lib/qory-codex-home` in the container, a fixed variable: a `CODEX_HOME` in
`harness.launch.codex.env` does not apply behind a wall. Without a wall, `CODEX_HOME` is
the runtime's directory of the composed home, as before.

qory makes two folders for the home in `<user cache>/qory/runs/<run id>`, the folder of the
run's copy, or, for a run with no copy, a new folder at that path:

- `codex-home`, bound writable at `/var/lib/qory-codex-home`. Codex writes its sessions,
  its temporary files and its state database there. The home is outside `/tmp`, because
  Codex 0.167.2 writes its helper programs, such as `apply_patch`, under
  `$CODEX_HOME/tmp/arg0-linux`, and writes none when the home is under the temporary
  folder. Codex 0.167.2 puts its helper folder, `$CODEX_HOME/tmp/arg0-linux/…`, first on
  the `PATH` of the processes it starts, so the agent can change which program a later
  hook or MCP server of the same run finds for a name such as `git`.
- `codex-fixed`, with the parts of the home the agent may not change: `config.toml` with
  qory's additions, `hooks.json` with no hook, an empty `.env`, an empty
  `environments.toml`, an empty `AGENTS.override.md`, the harness's `AGENTS.md`,
  `qory-harness-home`, and copies of the harness's `rules/`, `skills/` and `agents/`. qory
  binds each one read-only at its path under `/var/lib/qory-codex-home`, so a write into
  it fails, and so does a move or a removal of one of them. Whatever qory's umask, each
  folder in `codex-fixed` has mode 0755, and each file 0644, or 0755 when its owner may run
  it.

The skills in `/var/lib/qory-codex-home/skills` are a copy outside the harness home, so a
script of a skill finds no harness home in the folders above it. Such a script reads the
path in `/var/lib/qory-codex-home/qory-harness-home`: one line, the absolute path of the
harness home in the container, which is the value of `QORY_HARNESS_HOME`, and a line
break. The file is a regular file of mode 0644, bound read-only, so the agent cannot
change it or put another file at its path. When qory cannot write the file, the run
stops before Codex starts, and qory run exits with 1 and prints:

```text
qory run: Check the disk of the file in the next line, then start the run again.
  The write of the file with the path of the harness home failed: open <user cache>/qory/runs/<run id>/codex-fixed/qory-harness-home: <cause>.
```

The run stops in the same way when the path of the harness home has a line break, with
`Give --home an absolute path, with no line break in it or in the checkout folder's name.`
on line 1. The name of the checkout's folder is in the path of every home outside the
checkout, so a line break in that name stays with any `--home`: rename the folder.

Only a walled Codex run has `qory-harness-home`. A Codex run without a wall and a run of
another runtime have their skills in the harness home. A module ships no file or folder
of that name, at any depth under `files/<runtime>/`, for any runtime: the compose stops
with ``Remove `files/<runtime>/<path>` from module <name>.``, with the path up to that
name, and the next line ``The harness takes the path of its home from a file of that
name, so a module cannot ship one.``

The harness's Codex hooks are in neither folder's `config.toml` or `hooks.json`. qory writes
them, the hooks of `settings/codex/hooks.json` and then those of
`settings/codex/config.toml`, into `hooks.json` in a third folder, `codex-fixed/etc-codex`,
and binds it read-only at the folder of Codex's descriptor's `system_config`, `/etc/codex`.
A descriptor with more folders there gets one more such folder for each, `etc-codex-2` and
so on; a walled run whose descriptor lists none stops with ``Add a system_config folder,
such as /etc/codex, to ~/.config/qory/runtimes/codex.yaml.``, since only a machine's
descriptor of Codex can leave it out. Codex 0.170.0 runs a hook from `/etc/codex` as a
managed hook: it needs no stored hash, and a `hooks.state` setting with `enabled = false`
does not turn it off. Codex reads no hook of a `hooks.json` with one hook it cannot decode.
The compose checks each group and hook of each module's file and stops with ``Fix
`hooks.<event>[<group>].hooks[<hook>]` in `settings/codex/<file>` of module <name>.`` for
such a hook, numbered in that module's file. qory checks the composed files again before it
writes the hooks, and stops the run with the same line for such a hook, without the module
and numbered in the composed file. The bind hides a file or a folder that the image has at
`/etc/codex`, such as one with a `config.toml` or a `requirements.toml`, so an image that
the [build of the target's image](#the-build-of-the-targets-image) did not make may have
that folder. The folder has mode 0755 and `hooks.json` mode 0644. qory writes both as your
user, so the container can show them with an owner other than root. The bind is read-only,
so a write, a rename or a replacement of `hooks.json` fails, and so does a new file in the
folder.

Over that `hooks.json`, Forager binds a read-only copy, in which its hooks follow the
harness's. Forager's record the prompt, each tool call and each subagent in `events.jsonl`.
Codex runs no hook for a failure, so Forager reads it from Codex's session file: a failed
shell command, a failed MCP call and a patch that could not be written have a
`dev.qory.runtime.tool_failed`, and the page shows **Failed**. A command with exit code 1 and
no output, such as a search that found nothing, counts as finished. For a call that it refuses
in [a limited session](#a-limited-session-on-codex), `qory` sends the refusal to the run's
record after it gives it to Codex: `events.jsonl` gets a `dev.qory.runtime.tool_denied` with
the reason, and the run's page shows the call as **Not run: denied**. These calls have a start
and no end:

- a call refused by Codex, or by a hook that does not report it;
- a call whose check by `qory` ended with no answer, or whose refusal `qory` could not send
  within 250 ms;
- a patch that does not fit its file, and an image that is not there;
- a shell command that wrote a patch with `apply_patch`;
- a command that outlived its turn.

The main agent's texts come from the output of `codex exec --json`. A Codex run without a wall
has only those.

A bind does not hide a link: Docker binds the folder at the link's target, so a link from
`/etc/codex` to `/var/lib/qory-codex-home` would show the writable home there in place of qory's
folder. Forager stops such a run before Codex starts. Before it starts the agent's container, it
reads the target of each bind in the image, `/etc/codex` among them, and on a link there the run
closes as failed and qory run exits with 1. This holds for every walled Codex run, with
repositories or without. Forager prints:

```text
✗ wall docker: make "/etc/codex" a directory or file in the image, not a symbolic link: "/etc/codex" is a symbolic link in the image, which the engine follows, so the bind could resolve over another mount or over /qory
```

`config.toml` marks the checkout untrusted, at its path in the container and at
`/workspace`, so Codex reads no hook, rule or setting of the repository's `.codex`. It
marks the working folder untrusted at both paths too, with and without its links
resolved: in a submodule or a worktree, Codex
finds no git root for that folder and trusts it otherwise. Codex starts in the folder
that `-C` or `--cd` names, so each such folder in the run's Codex arguments is untrusted
too, resolved against the working folder, at both paths, with and without its links
resolved. A
walled read run gets `rules/read-access.rules`, which allows the `qory` commands a read
run uses and forbids each command of the modules' `read_denied_commands`; a run with any
other access gets none.

`config.toml` also sets `features.unified_exec_tty = false`, as the composed home's
`config.toml` does for a run without a wall. With a terminal, a shell that the agent starts
takes later commands through `write_stdin`, for which Codex 0.170.0 runs no `PreToolUse` hook,
so the harness's guard would not run for them. A call with `tty: true` fails with
``TTY execution is disabled by config; omit `tty` or set it to false.``, and an agent
cannot start an interactive shell.

`config.toml` also sets `web_search = "disabled"`, as the composed home's `config.toml` does
for a run without a wall. Without the key, Codex 0.169.0 turns web search on: cached, or live
in a run with `--sandbox danger-full-access`, which qory adds to a walled `codex exec` run. In
a walled run, qory stops `--search` and `-c web_search`, so the agent has no web search tool.

A walled Codex run copies the composed home's `skills/`, `rules/` and `agents/` with every
link replaced by the file or folder it leads to, since Codex 0.167.2 passes over a
`SKILL.md` that is a link. A link whose target lies outside the composed home, the folders
of the harness's modules and qory's module cache fails the run with ``Remove the link
`<path>` from the harness.`` and the next line ``It leads to `<target>`, outside the
harness's modules, and a Codex run copies only files inside them.``

qory removes both folders when the run ends, also when the copy stays. If qory is killed
or crashes, `<user cache>/qory/runs/<run id>` stays, with Codex's session transcript in
`codex-home/sessions`. Remove that folder yourself: qory does not remove it later. A run
with no copy whose folder `<user cache>/qory/runs/<run id>` exists stops before the agent
starts with ``remove the run's folder, or start the run again with another id`` and the
next line ``A walled Codex run writes its Codex home in a new folder, <folder>, and that
folder exists``.

### Codex arguments that stop a run

qory and Forager set the model provider, the settings and the hooks of a Codex run.
Forager puts its `--config` flags ahead of the run's Codex arguments, and Codex takes the
last flag for a key.

qory stops every Codex run, walled or not, before the agent starts, with exit status 1,
when an argument before `--` turns off the trust of the hooks, sets project trust, or
changes a hook setting:

- `--dangerously-bypass-hook-trust`, also with `=`: ``Remove
  `--dangerously-bypass-hook-trust` from the run's Codex arguments.`` and the next line
  ``A Codex run takes its hook trust from qory and Forager, not from the arguments.``
- `--trust`, also with `=`: ``Remove `--trust` from the run's Codex arguments.`` and the
  next line `` `--trust` saves trust for a project folder with no trust setting, and Codex
  then reads the folder's `.codex/config.toml`, which can set `features.hooks = false`. ``
- `--config <key>=<value>` in the forms `--config`, `--config=`, `-c`, `-c<key>=<value>`
  and `-c=<key>=<value>`, where the key is `hooks`, `features.hooks`,
  `features.codex_hooks`, `features.unified_exec_tty` or `projects`, a key under one, such
  as `hooks.Stop`, or the table `features` above them: ``Remove the `<flag>` flag and its
  value from the run's Codex arguments.``, where `<flag>` is `-c` or `--config` as typed,
  and the next line ``In this run, qory reserves `<key>`; the run takes no value for it
  from the arguments.`` For a table above a reserved key, the next line is `` `<key>` is a
  table that contains `<reserved key>`, which qory reserves in this run. ``, such as, in a
  run without a wall, `` `features` is a table that contains `features.hooks`, which qory
  reserves in this run. ``
- `--enable <feature>` or `--disable <feature>`, also with `=`, of `hooks`, `codex_hooks`
  or `unified_exec_tty`: ``Remove the `<flag>` flag and its value from the run's Codex
  arguments.``, where `<flag>` is `--enable` or `--disable` as typed, and the next line
  ``In this run, qory reserves `features.<feature>`; the run takes no value for it from
  the arguments.``

qory also stops a walled Codex run in the same way when an argument before `--` is one of
these:

- `--config <key>=<value>` in the same forms, where the key is another key that qory
  reserves in a walled run, `skills` or `cloud.skills`, a key under one, or a table above
  one, such as `cloud`, with the `--config` lines.
- `--enable <feature>` or `--disable <feature>`, also with `=`, for every feature other
  than `hooks`, `codex_hooks` and `unified_exec_tty`:
  ``Remove the `--enable` flag and its value from the run's Codex arguments.``, or the
  same with `--disable`, and the next line ``A walled Codex run takes no feature from its
  arguments, `<feature>` included.``
- `--oss` or `--local-provider`: ``Remove `<flag>` from the run's Codex arguments.`` and
  the next line ``A Codex run takes its model provider from qory and Forager, not from the
  arguments.``
- `--profile <name>`, `--profile=<name>`, `-p <name>`, `-p<name>` or `-p=<name>`: ``Remove
  `--profile` from the run's Codex arguments.`` and the next line ``A Codex run takes its
  settings from qory and Forager, not from a profile.``
- `--ignore-user-config`: ``Remove `--ignore-user-config` from the run's Codex
  arguments.`` and the next line ``A Codex run takes its settings from qory and Forager,
  not from the arguments.``
- `--search`: ``Remove `--search` from the run's Codex arguments.`` and the next line ``A
  Codex run takes its web search setting from qory and Forager, not from the arguments.``
- `--remote <addr>` or `--remote-auth-token-env <name>`, also with `=`: ``Remove
  `--remote` from the run's Codex arguments.`` and the next line ``A Codex run takes its
  app server from qory and Forager, not from the arguments.``, or the same with
  `--remote-auth-token-env`.

The key or feature is on the second line, so the first line does not grow with the key.
A key or feature has each control character written as an escape, such as `\n`.
Arguments after `--` pass unchanged.

A Codex run without a wall gets a shorter check of its other arguments, from Forager: the
run stops before Codex starts, with exit status 1, when a Codex argument before `--` is
one of these:

- `--config <key>=<value>` or `-c` in any form, where the key is a key Forager sets for
  Codex, such as `model_provider`, `web_search` or `features.apps`, or `model_providers`,
  `profile`, `profiles`, `responses_api_metadata`, `openai_base_url`, `chatgpt_base_url`,
  `experimental_realtime_*_base_url`, `skills` or `cloud.skills`, a key under one, or a
  table above one.
- `--enable` or `--disable` of `plugins`, `apps` or `connectors`.
- `--oss`, `--local-provider`, `--profile`, `-p`, `--search`, `--ignore-user-config` or
  `--remote`.

qory prints Forager's two lines: the fix, which contains the flag, then the cause. For
`-c model_provider=x` they are:

```
✗ remove the -c that sets model_provider from the launch's arguments
  the session sets that setting for Codex, or the setting changes where Codex sends its requests
```

For `--config <key>=<value>` and `--config=<key>=<value>` with a key Forager sets, they
are:

```
✗ remove the --config pair that sets <key> from the launch's arguments
  the session sets <key>, and a later pair overrides the session's value
```

Every other argument of a run without a wall passes unchanged.

### A run that may write works in a copy

A walled run that may write and has no run code never binds your repository, so it has no write
access to your `.git`, and git on your machine never opens a folder the run could write. A write
run from a run code, as a pool starts it, binds the checkout and pushes from it: see [The push
step of a write run](#the-push-step-of-a-write-run). qory clones your
repository to `<user cache>/qory/runs/<run id>/work`, `~/Library/Caches` on macOS and
`$XDG_CACHE_HOME` or `~/.cache` on Linux, and binds that clone in place of the checkout. Each
repository under `.qory/repositories` is cloned too. The harness goes into
`<user cache>/qory/homes/runs/<name>-<hash>/<run id>`, outside the clone, and the container has that
folder read-only. `qory` removes that folder when the run ends. A home from `--home` or
`harness.home` stays. The clone gets no
link to the harness, so a program that reads part of it from the checkout does not get that part:
see [What `qory run` does](#what-qory-run-does). A read run with no setup binds your checkout
read-only instead, and a read run with a setup gets the clone read-only: see
[Read workflows](#read-workflows).

The run starts from your commit at `HEAD`. It does not see your uncommitted, untracked or
ignored files, such as `.env`. A working folder that the commit at `HEAD` does not have
stops the run: commit it, or run qory in a folder that commit has. A repository with no commit stops the run
too, with one exception. A run with a run key that lists no repositories, in a folder where
`git init` ran and that has no commit, works like a run in a folder that is not a repository, with `.git` left
out of the copy. A filter in your global git configuration, such as Git LFS, and the submodules of each
repository apply before the run starts. A required filter that cannot run stops the run.

The clone has your `origin` URL with any credentials removed, your `origin/*` refs, and the
`user.name` and `user.email` of your repository's configuration. With no `origin` in your
repository, or an address that could still have a credential in it after that, it has none.

Three cases stop the run with their fix first:

- A partial clone: the clone has only the objects your repository has. The line has the
  commands that fetch the rest, such as `git fetch --refetch origin`.
- A folder that is not a repository, and that is your home folder or qory's state directory or
  contains one, or contains the folder of the runs' copies, `qory/runs` in your cache folder, with
  exit 2: the copy would have every file there, such as `~/.ssh`. Start the run from a folder
  that does not contain them. A home folder that is a repository runs when
  `--home` or `harness.home` sets a harness home outside it: its copy has only the files of the
  commit at `HEAD`. The default home is under your cache directory, which on macOS, and on Linux
  with no `XDG_CACHE_HOME` outside it, is inside your home folder.
- A folder of a run's copy under `qory/runs` in your cache folder: a run could have written
  it, so `qory run` and `qory harness compose` also stop there. Run qory in your checkout.

When the agent has ended, however it ended, qory runs the git session, unless a container of the
run may still run. In a run whose Codex session goes on in a new session on another model key,
the git session runs once, after the last session: see [A Codex session that stops for its
model key](#a-codex-session-that-stops-for-its-model-key). The session runs in a container
that qory starts on the run's engine itself: `docker run` with the run's image, the wall's user, the wall's
container runtime when one is set, at most 4096 processes, the agent's limits of memory and
processors when the wall sets them, no network and no capability. The container joins no gateway and runs no agent, and gets no model key and no run
code. It binds two folders,
both writable, and nothing else: the copy, and a new folder for its bundles. It never binds your
checkout. Its name is `qory-copy-<run id>`, with the run's label. qory first removes a
container of that name, which an earlier run with the same id can leave. When that removal fails,
no session runs, the copy stays, and the line of the git session that did not start ends with
`remove the container qory-copy-<run id> with docker rm --force qory-copy-<run id>: …`. It commits
what the agent left, with no setting from the copy's `.git` and no filter, and writes the run's
branch to a git bundle. First it gives itself read access to each file and folder that it owns
and cannot read, such as one of mode 000 that the agent made. With a branch
checked out that descends from your commit, the bundle has that branch, and its commits keep
their messages. With `HEAD` at your commit and the run's branch past it, with `HEAD` on a branch with
no commit, on a commit older than yours, or on a commit other than the run's branch's that does not
descend from yours, the bundle has the run's branch as it is. A commit of that working tree on the
branch would undo the branch's files, so the session commits it on `HEAD` instead, as
`refs/qory/run-<run id>/uncommitted`. After an amended commit or
`git pull --rebase`, with `HEAD` and the run's branch at one commit, the session commits as usual.
The ignore rules that keep a file out of the commit, with no line, are yours: the `.gitignore`
files of your commit at the start of the run, your `.git/info/exclude` and your global excludes
file. In a submodule, they are its `.gitignore` files at its commit. The setup's ignore rules keep
what the setup wrote out of the commit with no line too: each `.gitignore` as the setup left it
where the setup wrote or changed one, also one that ignores its folder, such as `.venv/.gitignore`
with `*`, and the `.gitignore` files of a repository that the setup made. A file that the agent
writes or changes under the setup's rules, or under a `.gitignore` that the agent wrote or changed,
stays in the copy, as the list below describes. The image needs git 2.32 or later, `cat`, `chmod`, `comm`, `cp`, `find`, `grep`, `mkdir`, `mv`,
`readlink`, `sh`, `sleep`, `sort`, `stat` and `tr` in `/usr/local/bin`,
`/usr/bin` or `/bin`: `qory image check` tests them. A write run in a copy that lists repositories
tests them too, in a first setup step named `Check tools`, in the setup container or, with `wall.setup: inside`,
in the agent's container. The step prints nothing when they are there. When one is missing in the
setup container, the run closes as a failed setup before the agent starts, with one line per missing
program, such as:

```text
qory run: install comm in /usr/local/bin, /usr/bin, /bin: the git session of a walled run runs comm from these folders, to compare the run's refs and commits with what the bundle has
```

The step has no test for a link at `/etc/codex` on a walled Codex run: Forager stops an image
with one before the agent's container starts, see [Codex behind a wall](#codex-behind-a-wall).

If the step exits 127 with no such line, which is what docker does for an image with no `/bin/sh`,
qory prints:

```text
qory run: install sh in /usr/local/bin, /usr/bin, /bin: the setup of a walled run runs sh from these folders, to run its script
```

Any other failure with no such line prints
`Fix Check tools: setup step <n> exited with <n>.`, also exit 126, where docker could not run the
command for another cause, such as the image's architecture.

With `wall.setup: inside`, you see each line once as the image's shell printed it, with no
`qory run:` in front, then a line such as `✗ claude exited 1`, though no agent started. The git
session then runs on the same image, qory keeps the copy, and you see a second line.

A run that lists no repositories has no setup, so it has no such step, and a read run has no git
session. The run's record has no session for the git session.

While the run is open, the git session runs in the step `copy work out`, once qory has removed
the setup container and no container of the run is left. In four cases qory closes the run
first:

- The gateway closed the run during the agent's session.
- The agent's join returned an error after the agent may have run, as when the link to the
  gateway is lost.
- The step `copy work out` could not start, as when the link to the gateway is lost after the
  join. After an agent that succeeded, the run closes `failed` with -1, and `qory run` prints the
  step's error and exits 1, even when the work comes back.
- The run's wall removes the agent's container only at the close.

Then the git session runs after the close, when the close shows that no container of the run is
left, and its work comes back as usual. Its lines reach only your terminal, and a failure changes
only `qory run`'s exit status.

A setup container that could not be removed after the agent's session is a container of the run
that could not be removed: nothing comes back, as the end of this section describes. After an
agent that succeeded, the run closes `failed` with -1, or `cancelled` with the reason
`interrupted` when a signal cut the removal, and `qory run` prints the removal's error and exits
1.

Part of the run's work can stay in the copy:

- A repository the run made, with a commit or a change, or a change in a repository inside a
  submodule. A repository inside a folder that the setup made, such as a submodule of a repository
  the setup cloned, is not in this list. Your ignore rules and the setup's keep a repository's
  folder out of this list when the rules in the copy cover it too and the setup's end is recorded:
  the change times of the files in its git folder then show the run's commits, as the item on the
  setup's ignore rules describes. With no record, a repository that the rules cover and that has a
  commit or a ref, also a bare one such as `.venv/b.git` and one in a submodule, is in this list.
  The session prints a line with its path.
- A file that an ignore rule covers, when that rule is not one of yours: the agent wrote or changed
  the `.gitignore` that has it, such as `foo/.gitignore` with `*`, in the repository or in a
  submodule. Such a file whose name has a line break keeps the copy, also when your rules cover
  each line of the name.
- A file that the agent wrote or changed under the setup's ignore rules, such as `cache/new.txt`
  with `*` in a `cache/.gitignore` that the setup wrote, or `tool/third/x.go` with `third/` in the
  `.gitignore` of a repository `tool` that the setup cloned. A commit that the agent made in a
  repository in such a folder, also a bare repository such as `cache/b.git`, is such a change too.
  The session finds these files by their change time, which the agent cannot set back as `touch -d`
  sets a file's time: after a setup that wrote or changed a `.gitignore`, made a repository, also in
  a folder that your rules ignore, or left a folder that qory could not walk, such as one more than
  64 folders deep, the container `qory-record-<run id>`, which binds the copy read-only, records the
  second in which the setup ended, and the session lists each file under the setup's rules with a
  later change time. A folder that the session cannot enter, such as one of mode `000`, is listed as
  one entry, such as `cache/`, when its change time is later. A folder that it can enter but not
  read, such as one of mode `0100` or `0300`, is listed whatever its change time, since a path below
  it can be reached by name. A file that the agent deleted, a file in a generated folder, such as
  `node_modules` (`contracts/harness/v1/generated-folders.json` and the composed modules'
  `generated_folders` name them), and the `.git/index` of a repository that has what the
  repository's `HEAD` has, as after `git status` rewrote it, keep nothing behind. A `.git/index`
  whose entries match `HEAD` is not checked further, so data that the agent writes into the index
  file by hand, outside its entries, does not come back. In a generated folder the session checks
  only git folders: a commit, a new ref or object, or a new repository there, such as a commit in
  `.venv/src/pkg` that `pip install -e` cloned from git, keeps the copy, and the line lists its
  files in the git folder. So does such a change in a repository in a folder that your rules ignore,
  such as `vendor/dep` with `vendor/` in your `.gitignore`. A folder there that the session cannot
  enter and whose mode changed after the setup, such as `vendor/dep` at mode `000`, or that it can
  enter but not read, such as `vendor/` at mode `0100`, keeps the copy too, and the line lists it,
  such as `vendor/dep/`. A fetch or a reset to `HEAD` that writes only `FETCH_HEAD`, `ORIG_HEAD` and
  the reflogs, as `pip install -e` does again on an existing checkout, keeps nothing behind. A git
  folder that the agent builds by hand without a `HEAD` file and `objects` and `refs` folders, such
  as one with a renamed `HEAD` or one that has its objects and refs through a `commondir` file, is
  not checked in a folder that ignore rules cover, and its commits do not come back, as other files
  there do not. After such a setup, a name with a line break anywhere else in the copy keeps the
  copy, and the line lists none. A host clock that was set back between the setup and the agent can
  give a change a time before the setup's end: the session then misses the change, and the work is
  lost with no line. A `.gitignore` that ignores itself, which the setup writes into a submodule
  with an old modification time, as `tar` or `cp -p` do, is not in the record: every such run keeps
  the copy, and the line lists no file. A process of the setup that still writes under these rules
  while the agent runs keeps the copy too. When the record container failed or ran past its limit,
  any file under the setup's rules keeps the copy, and the line lists none. With `wall.setup:
  inside`, the setup runs in the agent's container and no record runs: what the setup wrote counts
  as the agent's, as the two items above describe, and the line lists no file.
- A file at the path of a link into `.qory`, such as `CLAUDE.md`, that is no longer a link and
  differs from the commit: it may have the run's text from `.qory`, so the commit keeps the path as
  your commit has it.
- A change in a repository that the setup made, such as a file the agent wrote there or a commit:
  the commit leaves that repository out. After the setup and before the agent starts, qory records
  the repository in a container that it starts as it starts the git session's, named
  `qory-record-<run id>`, which binds the copy read-only. No git on your machine opens the copy.
  The record has the `HEAD`, refs, reflogs and `.gitignore` files of the repository and of each of
  its submodules and worktrees, and what `git status` lists against `HEAD` there. The session finds
  a change in any of them. The reflogs show a commit that the agent made and then reset, and
  `.git/modules` one in a submodule that the agent then took out with `git submodule deinit`.
  `git status` runs with no filter, so a file under a filter, such as one of Git LFS, and a file
  that the setup left changed in a submodule, are a change only when they differ from what the
  setup left. A repository whose record qory could not make, such as one with a `.git` file or one
  whose record container failed or ran past the git session's time limit, and any other folder that the commit leaves
  out whole for the setup, such as one more than 64 levels deep, stay in the copy whether or not
  they changed.
- A commit or a change in a submodule that the clone did not copy, such as one that the agent set up.
- A repository inside a submodule that the session cannot check: one whose path is a link or goes
  through one, one more than 8 submodules deep, or one with no `.git` whose folder is not empty,
  such as a nested submodule that no update populated, with a file the agent wrote there.
- A file or a folder that the session cannot read after it gives itself read access, such as one
  that another user owns. The rest of the work comes back.
- Any other path that the commit leaves out and no ignore rule covers, such as a file in a folder
  with an empty `.git` folder, or in a gitlink's folder that has no `.git`. After the commit, the
  session lists each path that differs from the commit or that the commit does not have, other
  than the files of more than 100 MiB, the setup's files and the repositories the run made.
- A setup's file that the agent commits as it is, under a filter set only in the copy's git settings,
  `core.autocrlf=true` with a CRLF file, or `core.fileMode=false` with an executable file: the git that
  compares and commits has none of the copy's git settings, so a local run keeps the copy with no work
  lost.

Other lines of `git add` print too, such as its warning about a link at `.gitignore`. They keep
nothing behind.

The session leaves out of its commit each file of more than 100 MiB (104857600 bytes) that the
agent added or changed, in the repository and in each submodule the clone copied, and lists it. A
commit that the agent made keeps its files as they are. Such a file stays in the copy, and the
rest of the work comes back. The line lists the first 50 files, then the count of the rest, such
as `and 10 more`:

```text
qory run: left out of the run's commit, as each has more than 100 MiB: data/model.bin. They stay in the run's copy.
qory run: read the run's files in <folder>, run no git there, then remove the folder: it has the work that did not come back
```

A local run then keeps the copy and exits 1. A repository the run made has this line:

```text
qory run: part of the run's work did not come back: the copy has a nested repository the run made.
qory run: read the run's files in <folder>, run no git there, then remove the folder: it has the work that did not come back
```

Each of the other cases, a repository inside a submodule too, has this line in place of the first:

```text
qory run: part of the run's work did not come back: the copy has changes that git could not add to the run's commit, such as a file another user owns, a change in a submodule, or a file under ignore rules that the setup wrote.
```

When the agent changed files under the setup's ignore rules, the line ends with them, the first
50 and then the count of the rest:

```text
qory run: part of the run's work did not come back: the copy has changes that git could not add to the run's commit, such as a file another user owns, a change in a submodule, or a file under ignore rules that the setup wrote. Changed under the setup's ignore rules: cache/new.txt, tool/third/x.go.
```

Git LFS: because the session runs no filter, an LFS file the agent changes goes into the
commit as its full content, in place of a pointer.

The session reads the refs and reflogs of the copy, and of each submodule the clone copied, with
git on the copy's git settings, and overrides each setting that runs a program in these reads: no
pager, fsmonitor, signature check, signing program or hook in a hooks folder that the run set
runs. git 2.55 runs a hook that the git settings set with `hook.<name>.command` even with the
hooks folder off, and has no setting that turns such hooks off for every event. Each git command
that the session runs on the copy's git settings reads refs, logs or the index, which fires no
hook event.

A program the agent planted in the copy can run again in this session, in a container with no
network, so the session has a time limit: 5 minutes, plus a minute for each 20,000 files, folders
and links in the copy and a minute for each 2 GiB its files take on disk, at most 60 minutes. qory
counts them in the copy once the agent has ended, with `lstat`, follows no link, and stops
counting at 60 minutes. A sparse file counts only the blocks it takes on disk. A first signal to
`qory run` leaves the session that limit, within the time that the return of the work has after
the signal, and a second signal ends it. qory prints how long the return of the work may take:

```text
qory run: got SIGTERM: bringing the run's work back, for at most 30 minutes. Send a second signal to stop that.
```

Past the session's time, or if the session
exits with another status than 0, the run's commits do not come back, and qory keeps the copy:

```text
qory run: read the run's files in <folder>, and run no git there: the git session ran past its limit of 5 minutes, so the run's commits did not come back
```

Once the run's containers are gone, qory checks the bundle, fetches it into a new repository
with git's object checks on, and fetches the run's branch into your repository as
`qory/run-<run id>`. When a branch has that name or blocks it, the name gets a suffix:
`qory/run-<run id>-2`, `-3` and so on. git keeps no branch below another branch, so with a
branch named `qory` the names start at `qory-run-<run id>`. qory fetches the commits under the
run's prefix first, then makes the branch only when no branch has that name and no working tree
has it checked out, so no branch of yours moves, even one you made during the fetch: then qory
tries the next free name, at most 3 names in all. When another git process holds a lock on the
branch, qory tries again, at most 5 times in 30 seconds. When `git worktree list` fails, qory
makes no branch, since a working tree may have it checked out. When qory makes no branch, the commits
stay at `refs/qory/run-<run id>/branch`, and the line lists the run's refs. qory never checks the
branch out, so the files in your checkout stay as they are:

```text
qory run: the run's commits are on qory/run-0193 in /path/to/repo.
```

The check and the fetch have 10 minutes, and a minute more for each full GiB of the bundles, at
most 60 minutes. A bundle of more than 8 GiB (8589934592 bytes), which only the agent's commits can
reach, brings nothing back.

When the commits change a setting that qory acts on, such as `harness.launch` or `env` in
`qory.yaml`, or add a link, the line continues with what they change:

```text
qory run: the run's commits are on qory/run-0193 in /path/to/repo. They change these qory settings, links or repository folders: harness.launch.claude.command. Check them before you check out the branch.
```

**What comes back besides the branch.** Work that the run's branch does not have comes back under the run's prefix,
`refs/qory/run-<run id>`, in your repository:

| Ref under the prefix | What it has |
|---|---|
| `heads/<name>` | A branch that the run made or moved, such as one it committed on and left. |
| `tags/<name>` | A tag that the run made or moved. |
| `stash` | The run's latest stash; older stashes come back as `lost/<n>`. |
| `HEAD` | A detached `HEAD` at a commit that the branch does not have. |
| `lost/<n>` | The newest commit of each line of commits that only a reflog reaches: a commit made with `HEAD` detached, an older stash, or, with nothing past your commit on the branch, any such commit, such as one that a reset took off the branch. The commits of another new ref, such as one of `git notes add`, come back here too. |
| `uncommitted` | The changes in the working tree when the session makes no commit on the branch, as a commit on `HEAD`. In a sparse checkout, each path the checkout took out and the working tree does not have stays as `HEAD` has it. |
| `branch` | The commits of the run's branch, only when qory could make no branch for them. |

A ref other than a branch or a tag comes back only when it has a commit that your commit and the
refs at the end of the clone do not have. A remote-tracking ref that the run moved does not come
back. A branch or a tag that the run made or moved at a
commit you have, such as a tag of your commit, comes back too: qory checks that your repository has
that commit, and makes the ref in the same fetch. Each submodule that the clone
copied gets the same refs, under the same prefix, in your git folder of that submodule, such as
`.git/modules/<name>`. A change in a submodule comes back as its `uncommitted`, and a commit as its
`HEAD`. A file that the setup left in the submodule stays out.

When a ref of yours has that prefix or lies under it, as after an earlier run with the same id,
the refs come back under `refs/qory/run-<run id>-2`, `-3` and so on. qory fetches them with git's
object checks, all or none, and moves no ref outside the prefix and no `HEAD`. It fetches into
each submodule first: when one of those fetches fails, your repository gets no ref of the run,
and qory prints a line of at most 2000 characters with the fix for each fetch that failed or did
not run, such as
`fetch refs/heads/qory/run-0193 from <quarantine> into /path/to/repo by hand: …`. When the fetch
into a submodule worked, one more line follows:
`list the run's refs with git for-each-ref refs/qory/run-0193 in the git folder of each submodule
whose fetch worked: qory fetched them there under refs/qory/run-0193`. The line of the
branch says where they are:

```text
qory run: the run's commits are on qory/run-0193 in /path/to/repo. The run's other refs are under refs/qory/run-0193: list them with git for-each-ref refs/qory/run-0193.
```

With no commit on the run's branch, the line has the refs alone:

```text
qory run: the run's refs are under refs/qory/run-0193 in /path/to/repo: list them with git for-each-ref refs/qory/run-0193.
```

To take a ref's work, check it out or cherry-pick it, such as
`git cherry-pick refs/qory/run-0193/uncommitted`. Delete the refs when you are done:
`git for-each-ref --format='delete %(refname)' refs/qory/run-0193 | git update-ref --stdin`.

With no commit past `HEAD`, on the branch or under the prefix, qory prints `qory run: no action
needed: the run made no commit past its base commit`. Then it deletes the copy. When anything stops the return, qory
prints the cause and `qory run: read the run's files in <folder>, run no git there, then
remove the folder: it has the work that did not come back`, and `qory run` exits 1 for a session
that succeeded.

After a session that succeeded, a git session in the step `copy work out` that stops the return
also sets how the run closes: `failed` with the exit code of the step `copy work out`, or -1 when it has none. A signal
that cuts the session closes the run `cancelled` with the reason `interrupted`, exit 1. The run has
no time limit during the git session: the session has its time limit.
A return that stops after the run closed, in the check, the fetch or the copy back, leaves the run
`succeeded`, and `qory run` exits 1: only the close proves that no container of the run is left.

When removing a container of the run failed at any point of the run, even if a later removal
succeeded, that container may still run and write the copy. A network or a private folder of
the wall that stays does not count. Nothing comes back, qory runs no git session, qory keeps
the copy, and `qory run` exits 1:

```text
qory run: read the run's files in <folder>, and run no git there: a container of the run could not be removed and may still run and write the copy, so nothing came back from the run
```

In a copy that stays, qory renames each `.git` to `.git-from-run`, mode 0700, and the `HEAD` of
a folder that git would take as a repository. Run no git there: after a close that failed, a
container of the run can still write a new `.git` in the copy. Read the files, and remove the
folder when you are done.

A commit of the run, on the branch or under the prefix, that adds `.git` or `.qory` at the top of a
repository brings nothing back, and so does a bundle with a ref other than the run's branch and the
refs under the prefix that the table lists.

**Artifacts.** In a run not from Qory Apiary, `qory artifact push` keeps versions in
`.qory/artifacts`, which the commits leave out. Once the run's containers are gone, with or
without a commit and also past the limit of the git session, qory copies the regular files
of that folder from the copy to your `.qory/artifacts`, by the same rules as a folder that
is not a repository. A file you already have with other content stays, qory lists it, and
the run's version goes beside it as `<name>-from-run`.

Before the run starts, qory copies your `.qory/artifacts` and `.qory/work-item.json` into the
clone by the same rules. A run in a repository reads your versions and your work item with
`qory artifact pull` and `qory work-item show`, and numbers its versions after yours. If
`.qory/artifacts` has more than 100000 files or 8589934592 bytes, the run stops: remove old
versions first.

**A folder that is not a repository.** qory copies the folder and, once the containers are
gone, copies back the regular files that the run added or changed, and deletes those it
deleted. It leaves out links, every `.git` and `.qory`, and a qory file whose settings
the run changed. When you both changed a file, or you deleted a file that the run changed, your
version stays, and qory writes the run's version beside it as `<name>-from-run`, or as
`<name>-from-run-1` and so on when that name is taken. A file that the run deleted and you
changed stays. qory prints what it left out, the first 50 entries and then the count of the rest,
and what you both changed:

```text
qory run: you and the run both changed these files: yours stay, and the run's version of each is beside it with -from-run: notes.txt.
qory run: the run deleted these files, which you changed, so yours stay: old.txt.
```

When the run changed a qory setting, the copy stays with the run's version of each such file,
and qory prints its folder. Otherwise it deletes the copy.

The copy back writes at most 100000 files and folders and 8589934592 bytes. What the run
writes in a generated folder, at any depth, comes back and counts nothing toward those limits.
The generated folders are those named `node_modules`, `.venv`, `venv`, `__pycache__`, `target`,
`build`, `dist`, `.gradle` or `.next`, from `contracts/harness/v1/generated-folders.json`, and
those that a composed module lists in `generated_folders`, such as `bin` and `obj`. A regular
file with such a name counts. Those folders have a separate limit of 1000000 files and
folders, each such folder included, and 32 GiB in all. When the run writes more, qory leaves out
every such folder, lists the first 50 and the count of the rest, and keeps the copy, and `qory
run` exits 1:

```text
qory run: left out of the copy back, as the folders that builds and package managers write have more than 1000000 files and folders or 32 GiB in all: node_modules. They stay in the run's copy.
```

When qory cannot read a file or folder of the copy, or cannot write or delete it in your folder, it
leaves that entry out, copies back the rest, and deletes nothing in a folder it left out. It
lists the first 50 of those entries, then the count of the rest, and the copy stays with them:

```text
qory run: left out of the copy back, as qory could not read or write them: closed/new.txt.
```

**Mounts.** A read-write `--mount` or `wall.mounts` entry stops a walled run that works in a
copy or reads the checkout, since it would give the run write access outside the copy or the
read-only checkout. Read-only mounts
stay:

```text
make the mount /srv/data read-only, with :ro on --mount or in wall.mounts: a walled run reads the checkout or works in a copy of it, and a read-write mount lets it write your files directly
```

A run from a run code shows the cause in place of the fix, and the code is used:

```text
The mount /srv/data is writable, so the run did not start
  A walled run reads the checkout or works in a copy of it, and a writable mount lets the agent write the machine's files; the code is used
```

### Read workflows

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
base](#the-merge-of-the-base)). With no wall, such a run stops with `write_needs_wall`, as a write run does.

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
Docker](#nested-docker). An image that the run builds is used by its reference, and has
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
  [Commands of a work item](#commands-of-a-work-item).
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
  [A run that may write works in a copy](#a-run-that-may-write-works-in-a-copy): the setup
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
  once, after the steps (see [The steps before the session](#the-steps-before-the-session)).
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

#### A reading session in a run that writes

In a run whose documents set `shared_run` and have `access: write` or `write-no-push`, a
session is a reading session when its level is `read` and its workflow has no
`review_group`. Its workflow declares `read`, or its `session_access` is `read`. It can be
any session of the run, also the first:

- It sees the run's checkout as the session before left it, read-only, with the rules of a
  read run (see [Read workflows](#read-workflows)). It gets no Docker daemon and no outbox,
  and qory removes the setup container before it starts.
- qory commits, pushes and stores nothing for it, and runs no full suite after it. In a write
  run, qory merges the base after it (see [The merge of the base](#the-merge-of-the-base)).
- With no wall, with `wall.setup: inside`, or when the setup container is not removed, it
  stops the run with the reason and the lines of a read run. Before a later session, the
  first line ends with `so the session did not start`.
- The session after it has the run's level and the writable checkout again.

The run's level is the level of its first session above `read`. When session 1 is a reading
session, the checkout, its branch and the setup are those of a run that writes.

#### A review session in a run that writes

Every session of a run has the run's level, with two exceptions: a reading session (see [A
reading session in a run that writes](#a-reading-session-in-a-run-that-writes)) and a review
join. A review join is a later session whose level is `read` and whose workflow has a
`review_group`, after a session above `read`. A run at `write-no-push`
pushes no commit of its sessions, so its review join reads the commit that the checkout is
at and no suite, see [A review after Verify](#a-review-after-verify). The
workflow of any other later session must have the run's level, or the run stops before the
session as in [A run of several sessions](#a-run-of-several-sessions). A review join never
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
  suite](#the-full-suite). When the run has no suite result for the pushed commit and that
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
  see [The full suite](#the-full-suite), never the one in the status file, which the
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
  Codex](#a-limited-session-on-codex). On Claude Code, the agent's arguments end with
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
  base merges it after the session, see [The merge of the base](#the-merge-of-the-base).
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

#### The findings of a run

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
  the base](#the-merge-of-the-base)). The base is `qory.branch_base`, the commit where the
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
  hooks](#agent-hooks).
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

### A review after Verify

Verify takes two sessions of one run at `write-no-push`. Before them, qory merges the base
into the work branch, tests the merge commit and pushes it (see [The merge of the
base](#the-merge-of-the-base)), so the locked checks, the Verify session and the review have
that commit. A base that moves during the run is not merged. The Verify session writes its
checkout, pushes nothing, runs no full suite and starts no reviewer. Give Verify's
workflow `judges: false` in the harness, so that its session records `escalate` or no
verdict, see [The verdict of a session that does not
judge](#the-verdict-of-a-session-that-does-not-judge). qory does not check this: a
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
session](#the-steps-before-the-session). Each runs in the first pass, on the commit under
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
  check](#a-work-item-that-needs-no-locked-check), the review starts without step results.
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
work item that needs no locked check](#a-work-item-that-needs-no-locked-check), the base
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
check or scenario** in [The steps before the session](#the-steps-before-the-session).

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
that the lock is pinned to, see [The steps before the session](#the-steps-before-the-session).
A run with no lock, as its criteria need no locked check, reads the same version.
A newer version that no gate approved does not count. A verification of another version,
such as one of an earlier round on the same commit, counts as none. qory reads the
version's one file, `<type>.json`, for the ids of the criteria that are not removed. A
version with another number of files, a file of more than 16 MiB, or a file that is no
document of acceptance criteria makes every verification count as none, and a failed
download stops the run with `Fetching the acceptance criteria failed, so the review did not start`
on line 1.

For a [work item with no acceptance
criteria](#a-work-item-that-needs-no-locked-check), `matrix` may be empty, and qory
ignores `criteria_version`. The open finding of a criterion closes unless the verification
lists the criterion as `not_met`.

A finding of the check `verification` closes as fixed when the stage has a verification of
the commit and of that version of the criteria. A finding of a criterion closes when
`matrix` has the criterion as `met` or `person`, or when that version no longer has the
criterion or has it removed. A criterion that this run's steps have as not met gets
`<ID> is not met.` whatever the verification records, also one of an earlier run
(see **The judgement of the criteria** in [The steps before the
session](#the-steps-before-the-session)). Its problem is the row's evidence when `matrix`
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
session](#the-steps-before-the-session).

qory then sends the verdict as for a review join: `passed` when no blocking finding of
the stage is open, `changes-requested` otherwise, and none when the review session
recorded `changes-requested` or `escalate`. A review session that recorded a verdict and
left no report still gets the findings above, raised and closed, with no finding of a
report.

#### A reviewer with no valid report

In a review after Build or after Verify, an expected role with no valid report ends the run,
since Build has nothing to repair. A review session that recorded `changes-requested` or
`escalate` and left no report at all is no such case. qory posts the findings of the round,
with none for the report, sends no verdict and starts no later session. The run closes `failed` with `harness_invalid`
and exit 1, and `fault` in its `dev.qory.run.exited` has the module that provides the role's
agent, or the workflow's module when the compose lists no such agent (see [A fault file of
the harness](#a-fault-file-of-the-harness)). With more than one such role, `fault` has the
first one's module. When `from` in `fault` is `qory`, a module of the Qory harness, Qory
Apiary pauses the work item. qory's output and the log of a failed step of kind
`host`, `start session <n>`, have a line for each role:

```text
qory run: Fix the harness's <module> module: Reviewer <role> wrote no report.
```

For a report that qory cannot use, the part after the module has what is wrong with it.

#### The cause of a criterion that is not met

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

#### The list of changed check files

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

#### qory's temporary folder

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

#### Step copies on a Mac

qory runs each step before a session (see [The steps before the
session](#the-steps-before-the-session)) in a copy of the change. The copy must be on a
disk that tells letter case apart: on a disk that ignores case, a step could write a file
that it may only read through the same name in another case. A Mac's disk ignores case
unless you formatted it otherwise.

On such a Mac, qory keeps the step copies on a case-sensitive disk image,
`~/Library/Caches/qory/step-volume.sparsebundle`. The first run creates the image and
mounts it under `/Volumes`, as `qory-steps-<your user id>`. The image stays mounted for the
next run, and macOS unmounts it at a restart. After each step, qory removes the step's copy
and home folder, which are both on the image, but the image keeps the disk space that the
copies and the home folders used: it grows with each run, up to 64 GB. To get the space
back, delete the image while no run is going; the next run creates it again.

If qory cannot make the image, each step stops with `Run on Linux, or put the run folder on
a case-sensitive volume, then run again.` on line 1. The last line of the stop is `qory
could not make a case-sensitive disk image for the step copies: <cause>.`, where `<cause>`
is the error of `hdiutil`. If the image exists and only its mount fails, as after a run
that stopped while it created the image, delete the image while no run is going, then run
again.

The container engine must share `/Volumes` with its containers. This was checked with
OrbStack on macOS 26.7.1, which shares it with no setting. It was not checked with Docker
Desktop.

### The session that writes the locked checks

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
Codex](#a-limited-session-on-codex).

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

### A limited session on Codex

A review session and the session that writes the locked checks have limits on what they run,
read and write. On Codex, a `PreToolUse` hook of qory's, in `/etc/codex/requirements.toml`,
asks `qory` in the wall about each call before it runs. The model gets the reason of a refusal
and can go on.

- **Commands.** The session runs only the commands that its workflow needs: for a review, the
  checks script and `/qory/qory run verdict`, `work-item show` and `artifact pull`; for the
  locked checks, those of [the session that writes the locked
  checks](#the-session-that-writes-the-locked-checks). Both also run
  `find . -mindepth 3 -maxdepth 3 -path './.qory/repositories/*' -type d`, in this form alone.
  A command with a redirect, a variable, a substitution or a comment is refused, and so is
  each command after `;`, `&&`, `|` or a new line that is none of them. Characters in single
  quotes are text.
- **Reading.** Codex reads files through its shell, so the session gets the server
  `qory_review`, with the tools `read_file`, `list_directory` and `search_in_files`. It reads
  the folders of the session, `/tmp/qory-artifacts` and the harness's skills, by absolute
  path. In a review, these are the folders and files of the `Read` rules in [A review session in
  a run that writes](#a-review-session-in-a-run-that-writes). It leaves out the files that
  `modules/core/skills/run-artifacts/secret-files.txt` of the harness lists. `read_file` returns
  at most 24 KB. The last line of a read that is cut has the arguments that read on, also inside
  a long line. `view_image` shows images of the same folders.
- **Writing.** `apply_patch` writes only in the reports folder of a review, and in the checkout
  and the artifact folders of the session that writes the locked checks. It writes no file of a
  `.git` folder.
- **Agents.** The harness's reviewers have no shell, write only
  `<reports folder>/<agent>.json`, and start no agent. Another agent has the limits of the
  session.
- **Any other tool** is refused, except those that read the time or ask a person.

A call is refused, not run, when the hook fails, is killed or runs out of time. A `PreToolUse`
hook of the harness still runs and can refuse a call. One that changes a call refuses it, since
qory checked the call as the model made it, and one that runs no command stops the run.

**Use Codex 0.180.0 or later.** Before the session starts, `qory` tests the limits on the Codex
that is installed, which takes up to two seconds. Codex runs in the session's container and
working folder, with its files, flags and model, but with no key, no hook or server of the
harness, and a stand-in for the model inside `qory`. The stand-in makes Codex try what the
limits are about: a shell command, a patch, the start of an agent, a call whose hook is killed,
text for a running shell, a script that opens a file or a connection, and each other tool that
Codex has. One agent does start, and tries a shell command and a patch. `events.jsonl` has none
of these calls. The session starts only when `qory` was asked about each call and no refused
one had an effect. Otherwise, and when the test does not finish within 60 seconds, the error
names the cause:

```
Pin a version of codex that qory can limit, or update qory.
codex 0.191.0 ran a shell command that qory had refused, so the session does not start.
```

When Codex breaks the test off with an error, such as one about a key of `config.toml`, that
error is the last line:

```
Fix the error of codex, or pin a version that qory can limit.
codex 0.191.0 did not finish qory's test of the limits, so the session does not start:
Error loading config.toml: /var/lib/qory-codex-home/config.toml:3:1: unknown configuration field `modle`
```

A tool whose call does not reach `qory` stops the start too:

```
codex 0.191.0 has a new tool that qory cannot test: new_tool, so the session does not start.
```

### The plan of a write workflow

A workflow of a stack with `access: write` may name a plan type, `workflows.<id>.plan`,
an artifact type such as `build-plan`. The plan is the launch version of that type, and it
sets what a session of the workflow may push. A module of the stack declares the scope
check of the type in the `scope_checks` of its `qory-module.yaml`: one command for
each plan type (see `scope_checks` in `contracts/harness/v1/README.md`).

`qory harness compose` and `qory run` end with an error, before they start anything, in
two cases:

- The workflow has a `plan` and its access is `read`, `write-no-push` or left out:
  `` Remove `plan` from <workflow>, or set its access to write. ``, then `Only a workflow
  with access write has a plan, and the access of <workflow> is <access>.` and
  `workflows.<workflow> is in <file>.` on the next two lines.
- No module of the base stack declares a scope check for the type: `Add a scope check for
  <type> to a module's scope_checks.`, then `` You can also remove `plan: <type>` from
  <workflow> in the stack. `` on the next line, or both on one line when the first line
  has at most 98 characters. Two lines follow: `No module of the stack declares a scope
  check for <type>.` and `workflows.<workflow> is in <file>.`

Only a module of the base stack counts. A module that the checkout's `qory.yaml` adds to
the base can declare `scope_checks`, and the compose uses none of it: the repository under
work cannot supply the check of its plan. `qory harness compose` and `qory run` end with
an error when the program of a scope check is no file in the module, is a folder, or is in
an entry that an `exclude` or an `only` of the module leaves out. Line 1 of each of these
errors is the fix alone, and the module, the type and the path are on line 2. They also end
with an error when two modules declare a scope check for one type: line 1 has the type
and both modules when it has at most 98 characters, and otherwise line 2 has them.

A stack in which no workflow has a `plan` needs no scope check: `qory harness compose`
succeeds, and a `scope_checks` of a module is still read and checked.

`qory run` reads `plan` for the scope check of the push step.

#### The scope check before the push

Before the `git push` after a session of a write run from a run code, qory checks the
target's commits when its head is past the session's start: `Start` for session 1, and the
commit that the last push landed for a later session. A read target is not checked. A
failure stops the push, and the commits stay local.

1. qory makes a fresh clone of the repository's commits in the run directory: `git init`
   with no template, then a fetch of the head, by its id, with no tag and no ref, and
   a checkout of it, detached. After a merge of the base with conflicts, the fetch also takes
   the merge-start commit by the id that qory recorded, and qory sets `refs/qory/merge-start`
   of the clone to it. The clone
   has no branch, remote branch or hook that the agent wrote. A head that does not descend
   from the session's start stops the push.
2. A workflow with no `plan` may commit no file outside `.qory/`: the first commit that
   changes another file stops the push. A merge counts by its change from each parent, except
   a merge that ends qory's merge of the base, see [The merge of the
   base](#the-merge-of-the-base).
3. Otherwise qory runs the scope check of the plan type, from `scope-checks.json` in the
   home, as `<command> --inputs <inputs.json> --base <session start> --artifacts
   /qory-push-check/files`, where `inputs.json` is read-only, a copy of the session's file
   with the inputs as they came, not escaped. For the folder of a change request other than
   `.`, `--folder <name>` comes before `--inputs` and `--base`, with the folder's `name` in
   `qory.change_requests`. In that copy, `qory.start_artifacts` is `/qory-push-check/files`,
   and the entry of `qory.start_commits` for the checked repository has the path
   `/qory-push-check/artifacts`, the paths in the check's container. When the inputs have no
   entry for the checked repository, the copy gets one, with that path and the session start
   as `commit`. Every other member and entry is as written, and so is a member `track` beside
   `qory`, when the run's inputs have one. qory mounts the file read-only at the path after
   `--inputs`; the session's home has another copy that qory does not mount for the check. It
   runs in a container from the wall's default image, as a push check does: no network,
   every capability dropped, the home read-only, the clone as the working folder,
   `/qory-push-check/artifacts`, and the session's launch snapshot read-only at
   `/qory-push-check/files`. The clone is the one writable folder, since the check's git
   writes objects, and qory removes it after the check. The check runs as the clone's
   owner, qory's uid:gid. A session with no version of its plan type still runs the check,
   on a snapshot with no plan.

The launch snapshot is what the session's agent read at its start: the newest version of
the plan type that is neither cancelled nor a withdrawal, when the work item's stage writes
that type, and the approved version of each other artifact type, with an `index.json` that
lists only those versions, with the lines of the one that `qory artifact pull` writes. A
session whose workflow has a `review_group` has the newest version, on the same terms, of
every plan type that any workflow of the stack declares in `plan` and that its stage
writes, and the approved version of each other type. qory fetches it into the run directory
before the session starts, and copies it to `start-artifacts/` of the read-only inputs
folder; `inputs.json` has its path in `qory.start_artifacts`, and the session's start in
`qory.start_commits`.
A plan version that the agent pushes during the session is not in it.

Each failure ends the run failed, with its end code:

| Case | End code | Line 1 |
|---|---|---|
| The check exits 1 | `push_scope_refused` | `qory run: The commits do not pass the scope check of the session's plan, so qory pushed nothing.` |
| A workflow with no `plan` changes a file | `push_scope_refused` | `qory run: this workflow has no plan, so its commits may change no file outside .qory/; qory pushed nothing.` |
| The check runs past 30 seconds | `push_scope_refused` | `qory run: The scope check of the session's plan did not end within 30 seconds; qory pushed nothing.` |
| The check exits 2, 3 or another code | `harness_invalid` | `qory run: The scope check of the session's plan ended with an error, so qory pushed nothing.` |
| The home has no scope check for the plan type | `harness_invalid` | `qory run: qory could not run the scope check of the session's plan, so it pushed nothing.` |
| The clone fails | `repository_check_failed` | the same as the row before |
| The engine fails, or the program does not start | `machine_setup_invalid` | the same as the row before |

Line 2 has the repository: for exit 1 also the plan type and the commits, followed by at
most 50 lines of the check; for a workflow with no `plan` the workflow, the commit and the
file; for an error, `  Cause: ` and the cause. A run not from Qory Apiary has no run API
and runs no scope check.

#### The check for keys before the push

After qory commits what the agent left, and before the scope check, qory checks the commits
of each repository that the scope check checks for keys, on the same fresh clone, whatever
the plan type. The run ends failed with the end code `push_key_found` when a commit has a key,
also when a file is outside the plan.

qory still pushes the commits before the first one that it refuses, for a key or for a file
over 16 MiB. The shorter history passes this check and the scope check first, as a whole one
does. qory then merges no base, and a run that would merge it pushes in its step of kind
`commit`. The refused commit and those after it stay local. qory pushes nothing in any
repository when:

- the refused commit is the first new one of its repository;
- the shorter history fails a check: the reason is in the step's log;
- the last commit before the refused one has another `.qory` than the one that qory keeps on the
  branch, which would stop each later run of the work item.

qory checks each commit from the session's start, not included, to the head, except the
commits of a base version that qory merged, see [The merge of the
base](#the-merge-of-the-base):

- the path of each file that the commit adds or changes against its first parent;
- each line that the commit adds against its first parent, so a key that the start commit
  already had, in a line that no commit adds, passes;
- each line of the commit's message and headers, such as `author`.

The merge that ends qory's merge of the base after a conflict counts from the merge-start
commit, as in the scope check, so a line that the base added is not the session's.

A text has a key when it has:

- a key of a shape of Forager's masker, such as `sk-ant-` and 16 or more characters of
  `A-Za-z0-9_-`; the kind is a short name, such as `Anthropic key`, `GitHub token`,
  `AWS access key id` or `bearer token`, or the shape's name for a shape with none;
- the first line of a PEM private key, `-----BEGIN <words> PRIVATE KEY-----`; the kind is
  `private key`;
- a secret of the run that qory masks in what it prints, as it is, percent-encoded or
  JSON-escaped; the kind is `secret of this run`. A secret saved with a line break at its end
  is also masked and found without it, when 8 characters or more are left.

The value of a variable, from Qory Apiary, `--env` or `wall.env`, counts as a secret of the
run when the variable's name has one of these words, in any case:

- `KEY`, `KEYS`, `APIKEY`, `APIKEYS`, `PASS` or `PASSPHRASE`, as the whole word;
- `TOKEN`, `SECRET`, `PASSWORD` or `CREDENTIAL`, or its plural, or `PASSWD`, also at the end
  of a word, as in `PGPASSWORD`.

A word ends at each character that is not a letter. So a value of `SHOP_API_KEY` or
`OAUTH_TOKEN_URL` stops the push, and an address in `NEXT_PUBLIC_SITE_URL` does not. If the
value of a variable with one of the words is not a key, have the code read it from the
variable.

A password or token under another name does not stop the push, such as a `DATABASE_URL` with a
password in it, unless it has the shape of a known key. In Qory Apiary, store such a value as a
secret, not as a variable. For `--env` and `wall.env`, give the variable a name with one of the
words. qory masks the value in what it prints either way.

The line has the kind, the file, the line and the commit, never the key:

| Case | Line 1 |
|---|---|
| A key in a line of a file | `qory run: Remove the <kind> from <path>, line <n>, in commit <commit>. qory pushes no commit that contains a key.` |
| A key in the name of a file | `qory run: Remove the <kind> from the name of <path>, in commit <commit>. qory pushes no commit that contains a key.` |
| A key in a message or a header | `qory run: Remove the <kind> from the <part> of commit <commit>. qory pushes no commit that contains a key.` |
| More than 500 commits | `qory run: Make at most 500 commits since commit <start>. qory pushes no commit it cannot check for keys.` |
| A file over 16 MiB | `qory run: Make <path> 16 MiB or smaller in commit <commit>. qory pushes no commit it cannot check for keys.` |

`<part>` is `message`, or the header's name, such as `author` or `committer`. `<commit>` and
`<start>` are the commit's first 12 characters. Each line is masked as every line that qory
prints, so a key in a path shows as `***`. The last two cases end
`push_key_found` too. A check that fails, such as a git that fails on the clone, ends the run
`repository_check_failed`: `qory run: qory could not check the commits for keys, so it pushed
nothing.`, then the repository and `  Cause: ` with the cause. The harness's checks can scan
for keys too, as a second check.

### The steps before the session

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
   session's (see [A hidden harness](#a-hidden-harness)). A clone has only
   files of the commits that qory copied. A file that the setup writes in the checkout
   never reaches a step, even in a folder that git ignores. The setup commands do not run
   in a clone, so a submodule there is an empty folder until an install or the step's
   command fills it. The clones are in `step-clones/`, beside the inputs folder in qory's
   temporary folder (see [qory's temporary folder](#qorys-temporary-folder)). On a Mac whose disk ignores letter
   case, the clones are on a case-sensitive disk image, so the steps run there too (see
   [Step copies on a Mac](#step-copies-on-a-mac)). Before each step's
   command, qory runs the manifest's installs in the step's clone (see **Installs** in
   this section).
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
Before each step's command, qory runs each install, in the order of the list, in the
folder of its repository in the step's clone. Each install runs in a separate step
container, with the step's read-only places, the run's allow list and the install's
`minutes`. It gets no credential, except a package source marked `steps: read` (see [A
package source for checks](#a-package-source-for-checks)). The installs run again for each
step and in each put-back copy. What an install writes to its home folder, such as a tool
or a download, reaches the step's command (see **The home folder of a step** in this
section). What it writes to a system path, or anywhere else outside the clone and the home
folder, is gone when the step's command starts: put such tools in the run's image. The
installs' time counts in the run's time limit, and an install's `minutes` do not shorten
the step's.

When an install exits with a status other than 0, is stopped by a signal, or runs past its
`minutes`, the later installs and the step's command do not run. The step's `result.json`
then has `exit`, `signal`, `timed_out`, `limit` and `ms` set to `null`, `oom_killed` set
to `false`, and no `result_file`, and its folder has no `log` and no `result`. `install`
in `result.json` lists each install that ran, the failed one last. In [the review after
Verify](#a-review-after-verify), a locked check of the first pass whose install failed
gets the finding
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
under `runc` (see [Nested Docker](#nested-docker)), the line also says what the app asked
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
and output folder, runs the installs again, and has the step's `minutes` again. Its result
is the step's result, green or red. The step's folder in the results has only the second
run, only its output counts in the 256 MiB of the run, and the run's log has both runs. A
check that ran past its `minutes`, ran out of memory, ended on a signal or had a failed
install runs once, and so does one after which the app has ended.

**The home folder of a step.** A step's installs and its command share one home folder,
`/home/qory-step`, which is `HOME` in each of their containers. The folder is empty at the
step's start and removed at its end, and it has what an install writes to its home folder,
such as a tool or a download. It is not root's home: every step container runs as the
wall user. System paths are not covered: what an install writes to a system path, such
as `/usr/local`, does not reach the step's command. `HOME` is `/home/qory-step` in every
step, also in a step with no install, so a check does not find what the run's image has in
the image's home folder, such as a tool's settings file. Put such settings in the clone or
under a system path of the image.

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
`install.log`, the output of its installs when one ran, `result`, a copy of its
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
files](#the-list-of-changed-check-files).

**The judgement of the criteria.** Once the steps end, qory judges each acceptance
criterion from their results, outside every session, and keeps the judgement in the
process of `qory run`, which no session can write. A step counts for the criterion that
its id names: the criterion's id, a hyphen and a number, such as `ac-3-1` for a check of
`ac-3`. A step with another id counts for none. A criterion is not met when one of its
steps did not succeed on the commit, or in the put-back copy when `put_back.steps` lists
it, for a cause in the list of [A review after Verify](#a-review-after-verify): no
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
also reads the judgement, see [A review after Verify](#a-review-after-verify). A file, or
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
raises the findings that [A review after Verify](#a-review-after-verify) raises for the same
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

#### A work item that needs no locked check

A run has no steps and no `qory.step_results` when one of these holds:

- The work item has no version of `pinned_by.artifact`, approved or not, withdrawn or
  not. A version of a cancelled run counts only when a gate approved it. A work item on
  the fast track has none, and so may one that came from a person's change request.
- The approved version of `pinned_by.artifact` in the launch snapshot of session 1 has
  one file, `<type>.json`, a document of acceptance criteria, and a person or a demo
  checks each criterion that is not removed: its `check` is `Person` or `Demo: <title>`.
  A criterion whose `check` is `Tests` needs the locked checks, and so does a file that
  qory cannot read: the steps then run.

qory reads both once, before session 1. It still needs the docker wall, removes the setup
container and empties `.qory/artifacts` before the session.

#### A later session of a workflow with steps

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
see [A review after Verify](#a-review-after-verify).

### Qory's images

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
  steps before the session](#the-steps-before-the-session)).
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

### The machine image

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
| `forager.yaml` | `qory`'s machine settings, the whole file: see [forager.yaml](#forageryaml) |
| `gateway-ca.pem` | Optional: the certificate of the gateway or of its authority, in PEM, when no public authority signed it. It is added to the system's list |
| `run-code-lines` | Optional: the lines `registry`, `apiary` and `runtimes` of [the run code's file](#the-run-key-from-a-run-code) |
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

#### The machine's CPUs and memory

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

#### The machine's log and exit status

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
