# 🐝 Qory

Qory is an open-source platform for running AI agents on your own infrastructure. It is made of parts that connect through published contracts, so you can use one part alone or replace it. This repository holds the `qory` command, the part you start with:

1. **It builds the harness.** A harness is what your agent reads: instructions, skills, agents, commands and settings. You write it once, as modules, and `qory` composes it for every agent you use.
2. **It prepares the workspace.** One worktree per branch, set up and ready to work.
3. **It runs the agent in a sandbox.** Every connection is recorded, you decide which hosts the agent may reach, and your tokens stay outside the sandbox.

<p align="center">
  <img src="docs/assets/slogan.png" alt="Don't worry, use Qory" width="720">
</p>

## Why

You have many repositories. You use more than one agent. Each agent reads a different folder:
`.claude`, `.codex` and others. So every repository keeps copies. The copies drift.
Nobody knows which version a checkout runs.

And an agent acts unsupervised. It calls hosts you don't see. It holds your tokens.
Afterwards, you can't tell what it did.

## Install

```sh
brew install qoryai/tap/qory
```

Or with the install script, which puts the binary in `~/.local/bin`. Or with Go 1.27.5 or
above:

```sh
curl -fsSL https://raw.githubusercontent.com/qoryai/qory/main/install.sh | sh
go install github.com/qoryai/qory@latest
```

qory needs git 2.38 or later.

`qory update` installs the newest release, the same way this `qory` was installed. Every
command tells you when a newer release is out. `QORY_NO_UPDATE_CHECK=1` turns that off.
More: [qory update](docs/commands/qory_update.md).

## Try it

You need Claude Code, signed in.

```sh
mkdir hello && cd hello
qory setup example       # a stack with two modules
qory harness compose     # build the harness into this folder
claude                   # type /hello
qory run -- -p "/hello"  # the same, observed and recorded
qory harness remove      # clean up
```

## 1. Build the harness

A **module** is one piece of harness. One piece for every repository of your team. One
for apps on your framework. One for this repository alone.

A **stack** lists modules in order. The repository commits it in `qory.yaml`:

```yaml
apiVersion: qory.dev/v1alpha1
harness:
  target:
    runtime: claude          # or [claude, codex]
  modules:
    - name: core             # shared by every repository, pinned to a tag
      source: {git: https://github.com/acme/harness, ref: v2.4.0, path: core}
    - name: app              # this repository's module
      source: {path: ./harness}
```

`qory harness compose` builds one tree from the stack. It writes the tree the way each
agent reads it. The tree stays out of git.

- **One module, every agent.** Claude Code, Codex, Gemini CLI, OpenCode, Cursor, Copilot
  CLI, Amp, Goose, and any tool that reads `AGENTS.md`.
- **No silent overrides.** Two modules ship the same skill? `qory` refuses until the
  stack picks one.
- **A report.** `qory harness inspect` shows where every entry came from.

Think of Docker: a module is an image, the stack is the Compose file.

More: [docs/harness.md](docs/harness.md).

## 2. Prepare the workspace

```sh
qory worktree add feature     # ../wt-feature, on branch feature, harness composed
qory worktree add --pr 7      # check out change request 7
qory worktree remove          # remove the worktree and its branch
```

`qory.yaml` says what a new worktree needs: files to link, commands to run.

More: [docs/worktrees.md](docs/worktrees.md).

## 3. Run the agent safely

`qory run` starts the agent on its harness.

- **Observed.** All traffic goes through a proxy on your machine. Each run is recorded
  outside the checkout, in `~/.local/state/qory/runs/`, or under `$XDG_STATE_HOME/qory`
  when that is set; qory refuses a relative `XDG_STATE_HOME`.
- **Fenced.** Add a **wall**: the agent runs in a container. Its only way out is the
  proxy. You decide which hosts it may reach.
- **No tokens inside.** Behind a wall, the agent gets a placeholder. The proxy adds the
  real token on the way out.
- **Reported.** Optionally, every run reports to your server.

```sh
qory run                                    # observed and recorded
qory run --wall docker --image my-agent:1   # in a container; you build the image
```

More: [docs/run.md](docs/run.md).

## 4. Take on a work item

[Qory Apiary](https://github.com/qoryai/apiary) is the server where your team chooses, starts and
follows its work. Take on one of its work items on your own computer, in Claude Code or Codex:
`qory` prepares each workflow, checks the work and pushes it.

More: [docs/work-item.md](docs/work-item.md).

## The parts of Qory

`qory` works alone. The other parts add a server, machines and connections to outside systems:

- [Qory Apiary](https://github.com/qoryai/apiary): the server that runs report to, with the record of each run and the policy for what runs may reach.
- [Qory Forager](https://github.com/qoryai/forager): the programs that start the agent in the sandbox, record the session and keep your credentials outside the sandbox.
- [Qory Hive](https://github.com/qoryai/hive): makes and deletes the machines of a Qory Apiary node pool, a group of machines that runs dispatched work (not released yet).
- [Qory Harness](https://github.com/qoryai/harness): a harness of instructions, skills and agents that your repository extends and `qory` composes (not released yet).
- [Qory Integrations](https://github.com/qoryai/integrations): the contract for integrations, the programs that connect Qory to an outside system, and a Go package that tests a program against that contract.
- [Qory GitHub Integration](https://github.com/qoryai/qory-github): gives a run a GitHub token for the repositories the run works on, and keeps the token outside the sandbox.
- [Qory Integration Template](https://github.com/qoryai/integration-template): a starting point for an integration written in Go, with a working example that is tested against the contract.

## Commands

| Command                | What it does                                              |
| ---------------------- | --------------------------------------------------------- |
| `qory setup repo`      | Write the repository's `qory.yaml`                        |
| `qory setup example`   | Write the hello example into this folder                  |
| `qory setup machine`   | Write your `qory.yaml`: how `qory` runs here              |
| `qory setup shell`     | Completions, and a shell that follows worktrees           |
| `qory setup skill`     | Give your agents the Qory Apiary skill                    |
| `qory harness compose` | Build the harness (`qory hc`)                             |
| `qory harness inspect` | Show where each entry came from (`qory hi`)               |
| `qory harness remove`  | Remove the harness (`qory hr`)                            |
| `qory harness launch`  | Print the command that starts an agent on it (`qory hl`)  |
| `qory worktree add`    | Add a worktree, ready to work (`qory wa`)                 |
| `qory worktree remove` | Remove a worktree and its branch (`qory wr`)              |
| `qory worktree list`   | List every worktree and its branch (`qory wl`)            |
| `qory run`             | Run the agent, observed and recorded                      |
| `qory gateway`         | Run this machine's gateway for the runs of other machines |
| `qory config`          | Show every setting and where it comes from                |
| `qory update`          | Install the newest release                                |

Every command: [docs/commands](docs/commands/qory.md). The file format:
[contracts/harness/v1](contracts/harness/v1/README.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Contributions are made under the agreement in
[CLA.md](CLA.md).

## Licence

Apache License 2.0. See `LICENSE`. Qory™ is a trademark of 8wonders GmbH;
`TRADEMARKS.md` defines what you may do with the name.
