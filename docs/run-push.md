# What a run writes and pushes

## A run that may write works in a copy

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
see [What `qory run` does](run.md#what-qory-run-does). A read run with no setup binds your checkout
read-only instead, and a read run with a setup gets the clone read-only: see
[Read workflows](run-reviews.md#read-workflows).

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
model key](run-code.md#a-codex-session-that-stops-for-its-model-key). The session runs in a container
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
with one before the agent's container starts, see [Codex behind a wall](run-runtimes.md#codex-behind-a-wall).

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

## The push step of a write run

A write run of a work item ends with a push step: qory commits what the agent left, pushes
it to the branch `<write_place.ref>`, and stores a version of each output that the
session wrote (see [The outputs of a session](#the-outputs-of-a-session)). The next run
of the work item starts at the newest commit that a run
pushed and a person did not cancel, when that commit descends from the commit of its start
version. See [What the run takes from the response](run-code.md#what-the-run-takes-from-the-response). The step runs after each session of the run, once the agent exited, and before the
next session or the run's close. A setup container is gone by then: qory removes it before the step, in the wall step `remove the setup
container`, so no process in it writes the working folder after the check. Its kind is `push` and its name is `push <write_place.ref> to <system>/<path>`. In a run that merges the base, a step of kind `commit` and a step
of kind `merge` come first, see [The merge of the base](run-code.md#the-merge-of-the-base). A walled run
that runs the full suite or a hook after the session has the step of kind `commit` too, and
runs them between items 4 and 5 below, so on the commit that it pushes, unless a person pushes to the branch of a change request while
they run (see [Work on a person's change request](run-code.md#work-on-a-persons-change-request)). A read target of the documents is fetched and not pushed: the step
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
  base](run-code.md#the-merge-of-the-base)).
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
request](run-code.md#work-on-a-persons-change-request)). A push to any other ref, a signed push, and a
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
  key](run-code.md#a-codex-session-that-stops-for-its-model-key)). The run closes as the last session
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

### The head check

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

### The outputs of a session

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
the run built (see [The build of the target's image](run-target-image.md#the-build-of-the-targets-image)), or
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
response](run-code.md#what-the-run-takes-from-the-response)). A type that `deliver` lists and the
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
   fills](run-code.md#a-push-that-sets-a-member-that-qory-fills).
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

1. Runs the type's push check, see [Commands of a work item](run-work-item.md#commands-of-a-work-item).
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

### A fault file of the harness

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
valid report (see [A reviewer with no valid report](run-reviews.md#a-reviewer-with-no-valid-report)),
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

### The submit program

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

### The report of a push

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

## The plan of a write workflow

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

### The scope check before the push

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
   base](run-code.md#the-merge-of-the-base).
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

### The check for keys before the push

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
base](run-code.md#the-merge-of-the-base):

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
  is also masked and found without it, when 8 characters or more are left. A secret of several
  lines is also masked and found by its lines, such as a line of a private key.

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
