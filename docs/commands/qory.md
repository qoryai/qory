## qory

Get your coding agent ready to work, and keep it in check

### Synopsis

qory gets your coding agent ready to work, and keeps it in check.

  harness     build the agent's harness from modules, once for every agent you use
  worktree    give each branch a separate worktree, ready to work
  run         run the agent behind a proxy: recorded; behind a wall, fenced, no tokens inside
  access-key  make the key this machine signs its runs to the server with
  apiary      debug runs on a Qory Apiary server
  work-item   read the work item of this run
  artifact    pull and push the artifacts of a work item

It serves Claude Code, Codex, Gemini CLI, OpenCode, Cursor, Copilot CLI, Amp, Goose, and
any tool that reads AGENTS.md.

Start with qory setup repo in a repository, or qory setup example to try it.

Shortcuts:
  hc  harness compose
  hi  harness inspect
  hr  harness remove
  hl  harness launch
  wa  worktree add
  wr  worktree remove
  wl  worktree list

More: https://github.com/qoryai/qory

### Options

```
  -h, --help      help for qory
  -v, --verbose   print more of what the command does; each command's help lists what
```

### SEE ALSO

* [qory access-key](qory_access-key.md)	 - Make this machine's access key for its server
* [qory apiary](qory_apiary.md)	 - Log in to Qory Apiary, debug its runs and set variables
* [qory artifact](qory_artifact.md)	 - Pull and push the artifacts of a work item
* [qory config](qory_config.md)	 - Show every setting, its value, and the file it came from
* [qory destination](qory_destination.md)	 - Clone the destinations of this run
* [qory gateway](qory_gateway.md)	 - Run this machine's gateway for the runs of other machines
* [qory harness](qory_harness.md)	 - Build the agent's harness from modules
* [qory image](qory_image.md)	 - Check an image the wall runs the agent in
* [qory run](qory_run.md)	 - Run the agent on its harness, observed and recorded
* [qory setup](qory_setup.md)	 - Set up a repository, this machine, your shell, or your agents' skills
* [qory update](qory_update.md)	 - Install the newest release of qory
* [qory version](qory_version.md)	 - Print the version, the build and the harness format this qory reads
* [qory work-item](qory_work-item.md)	 - Read the work item of this run
* [qory worktree](qory_worktree.md)	 - Add, remove and list worktrees

