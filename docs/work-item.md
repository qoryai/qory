# Take on a work item on your computer

You can work on a work item of Qory Apiary in Claude Code or Codex on your computer, with
your sign-in there, in place of a machine. qory prepares each workflow, checks the work,
pushes it and stores its outputs in Qory Apiary.

## Set it up

You need:

- an account in Qory Apiary, and its address
- Claude Code or Codex, signed in
- git and Node, and npm for a workflow that writes code
- a git sign-in, over https or ssh, for the repository and the harness, that works without a
  question in the terminal

Then:

1. Run `qory apiary login https://apiary.example` in your terminal. Type your email and
   password, or press Enter at `Password` to get a code by email. qory adds itself to Claude
   Code and Codex, whichever you have.
2. Start Claude Code or Codex again, in a checkout of the project.

**Variables.** The project's tests have only your variables: Qory Apiary sends none of the
workspace's variables, secrets, or model keys. Claude Code passes qory every variable of the shell
that you started it in. Codex passes a few, such as `PATH`, and those in `env_vars` under
`[mcp_servers.qory]` in its `config.toml`. The log-in adds `SSH_AUTH_SOCK` there, for your SSH
keys.

**Files that git ignores.** The full tests run on a fresh copy of the commit. If they need a file
such as `.env`, add it to `worktree.copy` in `qory.yaml`, see [Links and
copies](worktrees.md#links-and-copies).

## Take it, work, give it back

1. Commit or stash your changes.
2. Type `work on 341`, or the key or address of the ticket. If a machine is working on it, a
   dialog asks whether to stop the machine. While you have the work item, no machine and
   nobody else works on it. Another member can free it on the work item's page.
3. The agent follows the workflow. You can talk to it and change files as in any session.
4. When the workflow's work is finished, the agent tells qory. qory checks the work, pushes it
   and stores the outputs. If something is wrong, the agent gets it back to fix.
5. Ask `what is next?` for the next workflow or decision.
6. To stop, type `give it back`. A machine can then go on after the workflows that ended. Only the
   one that you were in starts again.

If you close the program, start it again in the same folder and take the work item again. The
workflow goes on.

**Your branch.** For a stage that works on the code, qory switches your checkout to the work
item's branch, and merges the base branch into it. Commits of yours on that branch become part of
the work, also those that you did not push. When a workflow that changes code ends, qory commits
every change that git does not ignore, yours too, as author `qory`. It does not push when it finds
a key or a file outside the plan, and it never forces a push.

**What stays.** After you give the work item back, your checkout stays on its branch, with all
commits and files. Work that was not pushed is only there: take the work item again in that
checkout to go on with it. Drafts and reports are in `.qory/`, which git ignores.

**One at a time.** A checkout has one work item. For a second one, use another
[worktree](worktrees.md).

**A second repository.** If the work item has a change request in another repository, qory clones
that one into `.qory/change-requests/`, and checks and pushes the work there too. When you take
another work item, the clones move to `.qory/runs/`, and come back with their work item.

## Tests, hooks, and reviews

When a workflow that changes code ends, qory does this, in order:

1. It commits what is left.
2. It checks the work, and looks through the commits for keys and for files outside the plan.
3. It merges what others pushed to the branch, then the base branch.
4. It runs the project's tests on a copy of the result: `commands.install` and `commands.test` of
   `qory.yaml`, where the stage asks for the full tests. If they fail, nothing is pushed, and the
   agent fixes the cause.
5. It runs the project's hooks, `harness.hooks` of `qory.yaml`: a program on a copy, or an agent
   that Claude Code or Codex starts. A failed hook does not stop the push. The next round gets
   its finding.
6. It pushes that commit.

If the first workflow changes no code, qory tests the merge of the base branch before it, and
pushes the merge when the tests pass.

Before a workflow that verifies the work, qory runs the agreed checks on copies and starts the
app, so the app's port must be free.

For a review, Claude Code or Codex starts the reviewers as new agents. They read a copy of the
pushed commit.

## What runs with your rights

There is no [wall](run.md#the-wall) on your computer, so the workspace's network access rules do
not apply there. Where a workspace or repository is set to **Enforce**, only a machine can do the
work.

qory runs the project's commands, such as its tests, on your computer with your rights, in Codex
too. That includes what others pushed to the work item's branch. Codex's sandbox does not cover the
commands: through the code it writes, the agent can reach everything that you can. The same holds
for a hook's program.

- The tests use what your variables and the copied `.env` lead to, such as your local database. A
  Docker volume with a fixed name is yours too.
- `commands.install` installs on your computer. `pip install` alone, for example, installs into your
  Python: use a virtual environment in `commands.install` and `commands.test`.
- Where a stage passes without a person's approval, a program on your computer can pass it
  without a review.

**What leaves your computer.** qory pushes the commits to the git host. It sends these to Qory
Apiary:

- the outputs, the findings of reviewers and hooks, and what you decide
- the id, the time, and the first line of the message of each pushed commit
- the end of the output of failed tests, and for a failed hook its command and exit status
- your computer's name

qory does not send your conversation with the agent. The outputs go as the agent wrote them. In
findings and test output, qory hides the keys and passwords that it finds in your variables and in
copied files such as `.env`, but no password that is a plain word of up to 12 lower-case letters.

## Decide

When the work item waits for you, the agent shows what waits: the outputs, the findings, the
questions, and the link to the page.

- **Approve on the page.** What lets work pass a stage is only there, since programs on your
  computer run with your rights. Then ask the agent what is next.
- **The rest works from the session:** answers, comments, **Run again**, **Move back**, the undo
  of a change, and **Close work item**. Tell the agent that you want to decide, and a dialog
  opens. In Codex, type `yes` at the end to send it. What you send carries your name.

## Browser work and downloads

- **Mockups** need Chrome or Chromium. **Films** of the app need ffmpeg too.
- **Parsers.** Before the first workflow that writes code, qory downloads 49 MB from npm and
  GitHub, once for each computer, and again when the list of parsers changes. The checks of a
  small change use them. Without them, it may need the standard track.

After you install a missing program, start Claude Code or Codex again, then take the work item
again.

## When something stops

| What you see | What to do |
|---|---|
| `Push your branch … or rename it, then take it again. Only you have: …` | The next workflow pushes nothing, or the branch lacks commits that others pushed. To keep your commits in the work item, run `git pull --no-rebase` if others pushed, then push. Else rename the branch. |
| `Check that your git can read this repository, …` | Run `git fetch` in your terminal, in a checkout of the repository that the message names, and fix the sign-in. |
| `Nothing pushed. Take the … out of commit …` | A commit has a key in it. Ask the agent to take it out of that commit. |
| `Nothing pushed. Not in the plan: …` | Take the file out of the commits. If it is yours, keep it on another branch. |
| `Nothing pushed. Run git pull --no-rebase … first: …` | Somebody pushed changes that conflict with yours. Run the command and resolve the conflict. |
| `… conflicts with main in: …` | Ask what is next: the next workflow resolves the conflict. |
| `The tests failed after main was merged in, so the work item went back.` | The base branch breaks the project's tests with this work. Take the work item again to go on. |
| `Take the work item again: your work on it here has ended.` | Somebody freed or closed the work item. Take it again to go on. |
