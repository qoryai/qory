# The harness

A harness is what your coding agent reads before it works: instructions, skills, agents,
commands and settings. `qory` builds the harness of a repository from modules. The
repository commits the list of modules, not a copy of their files.

## The problem

Your coding agent reads its harness from the repository. You have many repositories. You
use more than one agent. Each agent reads a different folder:

- Claude Code reads `.claude`.
- Codex reads `.codex`.
- Gemini CLI reads `.gemini`.

So every repository contains one copy per tool. The shared part improves, and the copies
drift. Nothing shows which version a checkout runs with.

## Modules and stacks

A **module** is one piece of harness. For example:

- the piece every repository of your team shares,
- the piece for apps built on your framework,
- the piece this repository alone needs.

A **stack** lists modules in order. `qory` composes them into one tree. It writes that
tree the way each tool reads it. The tree is linked into the checkout and kept out of
git. A report lists the module every entry came from.

A module is written once. It serves Claude Code, Codex CLI, Gemini CLI, OpenCode, Cursor,
GitHub Copilot CLI, Amp, Goose, and every tool that reads `AGENTS.md` and
`.agents/skills`. A checkout can serve two tools at once. Both read the same harness.

### Like Docker, with one difference

The model is Docker's:

- a module is an image,
- the stack is the Compose file,
- the composed tree is what runs.

One rule differs on purpose. When two modules provide the same entry, `qory` refuses to
compose. The stack selects which one to keep. Nothing wins by coming last.

## Three steps

1. Write `qory.yaml` in the repository, or let `qory setup repo` write it:

   ```yaml
   apiVersion: qory.dev/v1alpha1
   harness:
     target:
       runtime: claude          # or both at once: [claude, codex]
       model: opus
     modules:
       - name: core             # what every repository of yours gets, pinned to a tag
         source: {git: https://github.com/acme/harness, ref: v2.4.0, path: core}
       - name: nextjs           # the harness for Next.js apps
         source: {path: ../harness/nextjs}
       - name: app              # this repository's module, committed with it
         source: {path: ./harness}
   ```

   Every module has a `qory-module.yaml`, which defines the module's name, or is a
   [Claude Code plugin](#add-a-claude-code-plugin).

2. Compose it:

   ```sh
   qory harness compose
   ```

3. Start your agent in the checkout. It reads the composed tree through the files it
   already looks for.

## Take a stack someone else delivers

A repository can also take a stack someone else delivers: a `qory-stack.yaml`. In its
`qory.yaml`, the repository:

- selects that stack under `extends`,
- defines what it composes it for under `target`,
- adds more modules.

```yaml
apiVersion: qory.dev/v1alpha1
harness:
  extends: {git: https://github.com/acme/harness, ref: v2.4.0, stack: nextjs}
  target: {runtime: claude, model: opus}
  modules:
    - name: marketing          # the harness repository exports it too
      source: {git: https://github.com/acme/harness, ref: v2.4.0, module: marketing}
    - name: app
      source: {path: ./harness}
```

The delivered modules cannot be changed. You can only leave out an entry of one: see
[Leave out an entry of a delivered module](#leave-out-an-entry-of-a-delivered-module).

A runner may already have the stack tree. It selects the base with
`qory harness compose -f <stack>` instead. The repository's file then contains no
version, ref or URL of it.

`-f` also takes a stack by reference: a folder of a git repository at a ref, written
`<https URL>#<ref>:<folder>`. The folder contains the `qory-stack.yaml`, and is a path
from the repository's root; `.` is the root:

```sh
qory harness compose -f https://github.com/acme/harness#v2.4.0:stacks/nextjs
```

The compose fetches the folder as it fetches a git module, then reads its
`qory-stack.yaml` as if `-f` selected that file on your machine. Each module the stack
lists by a path, or by a name alone, is read from the same repository at the same commit,
and the report records it as a git source. A module path outside the repository stops the
compose. The URL is https only, and the ref and the folder are required. A folder that is
absolute, has a `..` segment or is not in the repository stops the compose with exit 2.

Under `extends`, the compose reads the repository's file for its document and its
`worktree` keys. Its `git` and `env` keys and its machine harness settings, such as
`model` or `force`, are left out: your `qory.yaml` and the files above the checkout
set those. The compose prints a `read` row with what it took from the file, and an
`ignored` row with the keys it left out, when the file sets any:

```text
read     qory.yaml  (target claude opus, 1 module, 12 extensions, worktree.base main)
ignored  qory.yaml: harness.model, env  (under extends, only ~/.config/qory/qory.yaml and the files above the checkout set these)
```

## Add a Claude Code plugin

A folder with `.claude-plugin/plugin.json` is a module as it is. List it as you list any
other module, under the name in its `plugin.json`:

```yaml
harness:
  modules:
    - name: acme-notes
      source: {git: https://code.example.com/acme/plugins, ref: v1.2.0, path: plugins/acme-notes}
```

The compose takes the plugin's skills, agents, commands and output styles, the servers of
its `.mcp.json` and the hooks of its `hooks/hooks.json`. It lets a run use the skills,
commands and agents it composes from the plugin. A `skipped` row lists the parts that qory
does not read, such as `lspServers`.

Under `extends`, your modules add no servers and no hooks. For a plugin that has them, the
compose stops and prints the `exclude` to write:

```yaml
    - name: acme-notes
      source: {git: https://code.example.com/acme/plugins, ref: v1.2.0, path: plugins/acme-notes}
      exclude: {mcp: [notes], settings: [claude/settings.json]}
```

In a stack with a `review_group`, the compose also refuses a skill, a command or an agent
whose frontmatter its checks do not take, such as a skill with `allowed-tools: Bash`, and
prints the `exclude` in the same way.

The rules are in [the contract's section on a
plugin](../contracts/harness/v1/README.md#a-plugin).

## Publish stacks and modules

`stack` and `module` select what a harness repository publishes. It lists them in the
`exports` section of its `qory.yaml`. So nobody outside it depends on its
directories:

```yaml
exports:
  dir: ./harness               # where stacks/ and modules/ are; default: the root
  stacks: [nextjs]
  modules:
    - core                     # harness/modules/core
    - marketing
    - {name: nextjs, path: software-factory/plugins/nextjs}
```

A module listed with a `path` is read from that folder under the modules directory, here
`harness/modules/software-factory/plugins/nextjs`. A consumer selects it by its name,
`module: nextjs`. When the folder is inside another module, such as `software-factory`, a
copy of `software-factory` in the home leaves the folder out. A stack that selects
`nextjs`, by its name or by its folder, composes `nextjs` at `modules/nextjs`.

A listed module with a `process.yaml` at its folder root is a factory. The file is a
process template: a name, a summary, a description, a workspace type, a stack that
`exports.stacks` lists, a `qory.process/v2` process document, and optionally `target`, what
the runs change outside the workspace, `artifact_types`, the artifact types the workspaces
use, and `type_settings`, the JSON Schema of a run's type settings. An artifact type may set `audience` to say who it is for: `people`, the default,
or `agents`. qory passes the key on unchanged. Every command
that reads the configuration, `qory config` among them, checks the file, and checks that
the stack declares under `workflows` each workflow that the process runs. The fields
and their limits are in [the contract's section on a factory's
process.yaml](../contracts/harness/v1/README.md#a-factorys-processyaml).

A `qory.process/v2` document lists every process of the workspace: each with an id, a name,
its stages, and what starts it, such as take in, an event of a given kind, new feedback or
an application that a member allowed.
A `qory.process/v1` document reads as one process that starts at take in. See [the process
document](../contracts/harness/v1/README.md#the-process-document).

The harness repository states the qory it needs once, in its `qory.yaml`:
`qory: ">=0.5.0"`. That requirement applies to every stack it delivers.

### Declare a workflow

A stack lists under `workflows` the workflows that a run from a run code may start. A
run of the workflow `deploy` starts the first of these that the runtime can start: the
skill `workflow-deploy`, the command `workflow-deploy`, the skill `deploy`, the command
`deploy`. The stack and `process.yaml` use `deploy`, and qory adds the prefix when it
starts the run. A plain name works. When a harness ships both names, the prefixed one runs:
the hello example has the skill `workflow-hello` for a run and the command `hello` for a
person. Codex starts only skills.

A workflow's id is a lower-case letter, then up to 54 lower-case letters, digits and
hyphens. The limit is 55 characters, so `workflow-<id>` has at most 64 characters.

Give each workflow a `name` too: the text a person reads in place
of `deploy`. The name is one line of 1 to 60 characters, and no two workflows of the stack
have the same one, whatever the case and the spaces. The process and the run keep using
`deploy`.

```yaml
workflows:
  deploy:
    name: Deploy the site
    access: write
```

A stack whose workflow has no name fails with exit 2:

```
Add workflows.deploy.name, at most 60 characters.
  The workflow has no name, which a person reads in place of its id.
  workflows.deploy is in /repo/stacks/core/qory-stack.yaml.
```

The harness section of a `qory.yaml` that defines a stack needs `name` too.

So the stack ships a skill or command, under either name, for each workflow it lists.
When none of the stack's modules composes one, after their `exclude` and `only`, the
compose fails with exit 2:

```
Add skill or command workflow-deploy to a module of core@4b8e2f1a9c7d, or remove workflow deploy.
  The base stack core@4b8e2f1a9c7d declares the workflow deploy in its qory-stack.yaml.
  No module of core@4b8e2f1a9c7d ships a skill or command workflow-deploy or deploy.
```

A module that a checkout adds to the stack does not count, because the stack lists the
workflows. A checkout's exclude does not count either: the compose checks what the stack's
modules ship before it applies that exclude.

The skill or command that starts a workflow starts each agent its documents reference.
When nothing fills such an agent role, the compose fails with exit 2, and the error shows
the role and the workflow:

```
Add a module that fills agents/demo-author, or drop record-demos from the workflows and process.
  The base stack software@4b8e2f1a9c7d declares the workflow record-demos. Its skill workflow-record-demos of module software-factory starts agents/demo-author, and no module ships or provides that agent, and the stack does not bind it.
```

Add the module that provides the agent, or bind the role to an agent a module ships. A
stack that has no module for the role excludes the workflow's skill, and lists the
workflow in neither its `workflows` nor its process.

### Give a role a contract

A module that references a role, such as `${qory:agents/developer}`, can list the parts
an agent needs to fill it. Write the role as a map in `qory-module.yaml`, with the path of
a contract file inside the module:

```yaml
roles:
  agents:
    developer: {fill: one, contract: roles/developer.yaml}
```

```yaml
# roles/developer.yaml
sections: [Guardrails, The work, Stop conditions, Expected output]
front_matter: [name, description, tools, model]
tools: [Read, Edit, Write, Bash]
tier: true
```

The compose checks every agent that fills the role, the agent that the base stack binds
included. For a group role, written `{fill: many, contract: roles/reviewer.yaml}`, it
checks each member. An agent that lacks a level-2 heading, a front-matter key, a tool or
a tier in its model fails the compose with exit 2, and the message lists each part it
lacks:

```
Complete agent python-developer of module python, or bind agents.developer to another agent.
  The contract roles/developer.yaml of module core requires these parts, which agents/python-developer.md lacks:
  - the heading "## Stop conditions"
```

The keys and what the compose checks are in [the contract's section on the role
contract](../contracts/harness/v1/README.md#the-role-contract).

### Group skills in folders

A module may group its skills in folders. qory writes each skill flat for every runtime:
at `skills/<name>` in the composed tree, and at `<name>` in each runtime's skills folder.

```
harness/skills/review/SKILL.md            the skill review
harness/skills/delivery/deploy/SKILL.md   the skill deploy
harness/skills/delivery/ci/fix/SKILL.md   the skill fix
```

A skill's name is its last folder, so `exclude`, `only`, `requires`, `bind`, `provides` and
`${qory:skills/deploy}` use `deploy`. A folder with `SKILL.md` is a skill, and everything
below it is that skill's files. Loose files in a group are skipped.

A skill refers to another skill by name with `${qory:skills/<name>}`, which resolves to the
registered name and gives no path. A relative path out of a skill's folder resolves differently
by how qory places the skill: as a link to the source folder, or as a copy.

A folder named after a runtime, such as `skills/codex`, is not a group, and neither is a link
or a folder that a variant reads skills from. Such a folder with no `SKILL.md` stops the
compose with exit 2, and so does a folder with no skill below it. The line shows the topmost
such folder:

```
Add SKILL.md to the folder, or put a skill in a folder below it.
  skills/review in module core has no SKILL.md and no skill below it.
Rename the folder, or read it through a variant.
  skills/tools/codex in module core is named after a runtime, and such a folder is not a group.
Point the link at a path that exists, or remove it.
  The link skills/tools/gone in module core leads nowhere.
```

Two skills of one module with one name stop the compose with exit 2, because an exclude
cannot separate them. Two names that differ only in case are one folder on a file system
that ignores case, so qory stops them with exit 2 on every file system, and a module composes
alike everywhere:

```
Rename skills/a/review or skills/b/review in module core.
  Each skill goes to skills/<name>, and both are the skill review.
```

```
Rename skills/a/Review or skills/b/review in module core.
  Each skill goes to skills/<name>, and these two names differ only in case.
```

### Let several modules add reviewers

A role is a name a document writes in place of an agent, such as
`${qory:agents/developer}`. One agent fills a role, and two modules that provide one role
stop the compose. A group role is an agents role that several agents fill, so each module
can add one. One module declares the group `many`, and each module adds its agents with a
list:

```yaml
# modules/software-factory/qory-module.yaml
roles: {agents: {reviewers: many}}
provides: {agents: {reviewers: [code-reviewer, test-reviewer]}}

# modules/python/qory-module.yaml
provides: {agents: {reviewers: [python-reviewer]}}
```

`Start ${qory:agents/reviewers}.` in a skill's body becomes `Start code-reviewer,
test-reviewer, python-reviewer.` The members come in module order, each once. A list in the
`bind` of your `qory.yaml` replaces the members, and an `exclude` leaves one out. A
reviewer that reads only some files lists them in its frontmatter, `paths: ["**/*.py"]`.
The home's `roles.json` contains each member with its `paths`, and the agent files that
qory writes for a runtime leave the key out.

A workflow can also name its reviewers one by one, with `reviewers: [proposal-reviewer]` in
place of `review_group`. Each name is an agent of the harness, or a role that one agent
fills. This starts no review session, and the agent files of these agents stay as they are.

A group that the `review_group` of a workflow names is the reviewers of a review session,
and on Claude Code their agent files have no Bash and no Agent, except when you [take on a
work item on your computer](work-item.md). qory writes the
frontmatter of each member itself, in this order: `name`, set to the entry's name, then
`description`, then `color`, `effort`, `maxTurns` and `model`, then `tools` without any
`Bash` entry (also one with a rule, such as `Bash(git)`), then `disallowedTools` with
`Bash` and `Agent` first and then the entries of the file. It keeps the body byte for
byte. The frontmatter must be a narrow form that every reader reads the same way, and
qory escapes or rewrites nothing in it. The frontmatter takes only the keys `name`,
`description`, `model`, `effort`, `maxTurns`, `color`, `tools` and `disallowedTools`. The
source file may also set `paths`, which qory reads and does not pass on to the file it
writes. Any other key, such as `permissionMode`, `hooks`, `mcpServers` or `skills`, stops
the build with `Remove the key <key> from the reviewer agent <path>, then run again`. The
build stops, with the fix on line 1, also when:

- line 1 is `---` followed by spaces, tabs or any other character that JavaScript's `\s`
  matches;
- line 1 is not exactly `---` and a line break: a file with no frontmatter, a byte order
  mark or a CRLF line end stops;
- the frontmatter is not closed, or does not parse, such as a key written twice;
- the frontmatter has a byte that is not printable ASCII or a line break, such as a tab;
- the frontmatter has a `---` between its fences, which Claude Code reads as the end of
  the frontmatter;
- the frontmatter has a `...` line, or a `<<` anywhere, which a reader may read as a
  merge key;
- a line with the key `name`, bare or in quotes, at any indent, has a value other than
  the entry's name once a comment, the spaces and one pair of quotes are removed;
- the frontmatter has a `name` that is not on exactly one such line at the start of a
  line;
- the frontmatter is a flow mapping, `{name: x}`;
- a key has a tag, or is not a word of letters, digits, `_` and `-`;
- a key or a value has an anchor, or a value is an alias;
- the frontmatter has a `name` other than the entry's name;
- `tools` or `disallowedTools` has a `*`, or an entry that is not a word of letters,
  digits and `_` that starts with a letter, or such a word with one `(...)` with no comma,
  space or parenthesis in it: `Bash(git log *)` stops;
- a value is not a string, a bool, an int or a list of them;
- a string has a character outside printable ASCII other than `\n`, `\t` and `\r`;
- an int or a bool is written in another form than `true`, `false` or the decimal number,
  such as `007` or `True`, or a value is a plain `yes`, `no`, `on`, `off`, `y` or `n`;
- `tools` has nothing left once Bash is removed;
- the entry's name has a character outside printable ASCII, or a `---`.

The stops for a `<<` and for the `name` lines apply to every agent on Claude Code, the
reviewer or not. qory checks the text of the frontmatter, line by line, so that every YAML
reader reads the entry's name. A line in the body stops nothing.

The checks of a reviewer run before the stops of every agent. A reviewer whose line 1 is
not exactly `---`, whose frontmatter or entry name has a `---`, or whose frontmatter has
a merge key `<<` gets `Fix the frontmatter of the reviewer agent <path>: <what to do>,
then run again` in place of `Write --- alone on line 1 of the agent <path>`, `Remove the
--- from the frontmatter of the agent <path>` or `Rename the agent <path> to a name with
no ---`. The stops for spaces after `---` on line 1, for a `<<` in a value and for the
`name` lines keep their line, with `reviewer agent` in place of `agent`.

In a stack with a `review_group`, the `permissionMode` of every agent on Claude Code is
missing, `default`, `dontAsk` or `plan`, because a review session can start any agent. Any
other value, also a null or a value that is no string, stops the build with `Set
permissionMode to default, dontAsk or plan in the agent <path>, or remove it, then run
again`. A line with the key `permissionMode` at any indent with another value, such as a
line in a block of text, stops it with `Set line <n> to permissionMode: default, dontAsk or
plan in the agent <path>, then run again`. A reviewer has no `permissionMode`. In the
frontmatter of every agent of such a stack, a character other than a printable one, a tab,
a line feed or a carriage return before a line feed stops the build with `Remove the
character U+<hex> from line <n> of the agent <path>, then run again`, and a byte that is
not UTF-8 stops it too. This covers a line break such as U+2028, where a YAML reader starts
a new line, and a byte order mark inside the frontmatter, which makes yaml.v3 skip the
first character of each line; qory checks the lines at line feeds alone. One byte order
mark before the `---` of line 1 stays allowed.

In a stack with a `review_group`, a skill, a command or an agent on Claude Code whose
frontmatter does not pass the checks of this section stops the build. One refusal has every
such part of a module, with the `exclude` that leaves them out, then the cause and the edit
of each:

```
Add these parts to the exclude of module acme-notes in qory.yaml.
  Module acme-notes has the parts {commands: [note], skills: [draft]}.
  The stack has a review session, and their frontmatter does not pass its checks.
    commands/note: allowed-tools is not a list of Read, Grep and Glob, the only tools that a command may allow beside a review session.
    skills/draft: The frontmatter has the key user-invocable, and beside a review session a skill may set only the keys name, description, argument-hint, paths, notes_for, license, version, compatibility and allowed-tools.
  Or, if you maintain the module, edit them:
    commands/note: Set allowed-tools to Read, Grep or Glob, or remove it.
    skills/draft: Remove the key user-invocable.
```

This section writes each edit with the file's path. Only a reviewer, which the review
session needs, is refused alone, with its path and no `exclude`.

In a stack with a `review_group`, the frontmatter of every skill and command on Claude
Code, notes included, sets only the keys `name`, `description`, `argument-hint`, `paths`,
`notes_for`, `license`, `version`, `compatibility` and `allowed-tools`. Claude Code adds
the tools of `allowed-tools` to the allow rules of the session once the skill runs, so
`allowed-tools` lists only `Read`,
`Grep` and `Glob`. Any other key, such as `context`, `agent` or `hooks`, stops the build
with `Remove the key <key> from the skill <path>, then run again`, or `command` in place of
`skill`. Another tool in `allowed-tools` stops it with `Set allowed-tools to Read, Grep or
Glob in the skill <path>, or remove it, then run again`. A line with `allowed-tools`,
`context`, `agent` or `hooks` at any indent, such as a line in a block of text, stops it
with `Remove the key <key> from line <n> of the skill <path>, then run again`; the one
`allowed-tools` line at the start of a line that qory reads as the key is checked by its
value and its text. Its text after the colon has only `Read`, `Grep` and `Glob`, commas
and spaces, or is empty with lines of `- <tool>` after it, one tool on each line. A `#`, a
quote, a bracket or any other character there stops the build with `Write allowed-tools
on line <n> of the skill <path> as Read, Grep or Glob, then run again`. Spaces after `---`
on line 1 stop the build with `Remove the spaces after --- on line 1 of the skill <path>,
then run again`, and a `---` in the frontmatter, where Claude Code ends it, with `Remove
the --- from the frontmatter of the skill <path>, then run again`. A line that starts
with `? `, an explicit key, stops it with `Remove the ? from line <n> of the skill <path>,
then run again`, and a frontmatter in `{ }` or `[ ]` with `Write the frontmatter of the
skill <path> with one key on each line, not in { } or [ ], then run again`. A line that
starts with `...`, which ends a YAML document, so that qory reads no key after it, stops
it with `Remove the ... from line <n> of the skill <path>, then run again`. A character
other than a printable one, a tab, a line feed or a carriage return before a line feed,
such as U+2028 or a byte order mark, stops it with `Remove the character U+<hex> from line
<n> of the skill <path>, then run again`, as for an agent. An
`allowed-tools` that qory reads from no plain `allowed-tools:` line, such as a quoted key
with an escape, stops it with `Write allowed-tools: once, plain, at the start of a line
in the skill <path>, then run again`. `name`, `description`, `license` and
`compatibility` are strings, `version` is a string or a number, and
`argument-hint`, `paths` and `notes_for` strings or lists of strings. qory reads an
`argument-hint` on the line of its key as text, so `argument-hint: [file] [--verbose]`
builds; only an `argument-hint` on the lines after its key has a type. A value of another
type, such as a map, stops the build
with `Set <key> to a string in the skill <path>, then run again`, or `a string or a list
of strings` for `argument-hint`, `paths` and `notes_for`, or `a string or a number` for
`version`.

The step that writes the agent files of Claude Code stops with `Compose the reviewer agent
<path> for a runtime that can deny it commands, then run again` when it writes a reviewer
for a runtime that cannot deny the agent its commands.

The frontmatter of an agent, the reviewer or not, and of a skill's `SKILL.md` has at most
64 KiB on every runtime. The compose stops a larger one before qory parses it, with
`Shorten the frontmatter of the agent <path> to 64 KiB or less, then run again`, or
`skill` in place of `agent`.

### Notes

A note is a skill that holds knowledge for the agents of some roles. Give the skill the
frontmatter keys `notes_for`, a role or a list of roles, and `paths`, one glob or a list
of globs from the checkout root:

```yaml
---
name: python-naming
description: Naming rules for Python code.
notes_for: developer
paths: ["**/*.py", pyproject.toml]
---
```

Exported modules and the modules of a repository write notes. A skill with
`paths` and no `notes_for` is no note. `paths` has the grammar of an agent's `paths`,
which [the contract](../contracts/harness/v1/README.md#the-module-manifest) states: `**`
matches any number of directories, `*` and `?` match within one directory, and every
other character, `[`, `{` and `\` included, is literal. The compose checks both keys of
each note it composes, and not a skill that an `exclude` or an `only` leaves out. It
stops with exit 2 when:

- a role in `notes_for` is one that no agent fills: `Set notes_for in python-naming of
  module python to a role the stack fills.`, then `The stack fills no tester
  role.` and `The stack fills developer and reviewers.`;
- the stack fills no role: `Remove notes_for from python-naming of module python.`, then
  `The stack fills no role.`;
- a note has no `paths`, or an empty one: `Add paths to python-naming of module python.`,
  then `A note needs one path or more.`

The home has `role-notes.json`, written for every harness, with `{"notes": []}` when there is
no note. It is not the `notes.json` of a push check. A home that an earlier qory composed has
no `role-notes.json`, and `qory harness compose --check` reports it as differing until you
compose again. Each row is:

```json
{"name": "python-naming", "roles": ["agents/developer"], "paths": ["**/*.py", "pyproject.toml"], "module": "python", "layer": 1}
```

- `name` is the skill's name; its body is `skills/<name>/SKILL.md` in the home,
- `roles` is `notes_for` as a list, each role written `agents/<role>`, as `roles.json`
  writes a role,
- `paths` is the globs as written,
- `module` is the module that ships the skill,
- `layer` is 0 for a module of your `qory.yaml`, or of the stack you compose when it extends
  none, and 1 for a module of the base stack it extends.

Rows are sorted by `layer`, 0 first, then by module, then by `name` within a module. Layer 0
modules come in the order your `qory.yaml`, or the stack you compose, lists them; layer 1
modules in the base stack's order. A harness picks the notes for a file in this order.

These stop the compose with exit 2:

```
Write provides.agents.reviewers in module python as a list.
  provides.agents.reviewers in module python is one name, and reviewers is a group role.
Declare agents/reviewers as many in module python, or remove it.
  Module software-factory declares agents/reviewers as many.
Fill agents/reviewers, or remove the reference to it.
  The group agents/reviewers has no member.
  The reference is in skills/review/SKILL.md of module software-factory.
```

A reference to a group in front matter stops the compose as well, since a group resolves
to a list. A reference expands anywhere in a body, in a code span and in a fenced code
block too, and lists the members in the order of their rows in `roles.json`. The rules are in [the contract's section on
references](../contracts/harness/v1/README.md#references).

## See a collision

`qory setup example` writes a stack and two modules. Both modules ship a greet skill. The
README it writes lists the line to delete. Delete it, and watch `qory` refuse the
collision.

For a real repository, run `qory setup repo` instead.

## What you get

- **The files your tool reads.** They are linked to a composed tree under `.qory` and
  kept out of git. Your `settings.local.json` stays yours.
- **Settings merged from every module**, in the tool's format. Permission lists join.
  Hooks join. A value set twice to different things is a collision. It is never a silent
  override.
- **MCP servers.** Each is one file in a module. `qory` writes them where every tool
  reads them.
- **Modules from two kinds of source:** a directory beside the repository, or a git
  repository at a tag. The report pins a git module by its commit.
- **Stacks and modules by name.** A repository that publishes stacks and modules lists
  them under `exports`. A consumer selects them by name, or selects any folder with the
  `path` of a git source.
- **One instruction file**, joined from the modules in order, under the name each tool
  wants.
- **A report** that lists the module of every entry. Two modules provide the same entry?
  You get a refusal, with the lines that resolve it.
- **Part of a module**, when that is all you want. See below.

### Branches, tags and commits

A git source's `ref` is a branch, a tag or a full commit id. A branch follows the remote:
each compose takes its current commit, and the module's row shows when it moved, such as
`core  main c522a5b0b1c2 → 9f1e2d3a4b5c`. A tag or a full commit id stays pinned to its
commit. Offline, compose keeps the cached commit and warns. A branch that is gone from the
remote fails; to keep the old harness, set `ref` to a commit id.

### Take part of a module

- `exclude` leaves things out: entries, the instruction section, settings fragments or
  variables.
- `only` takes the listed things, plus what they need. The module's manifest declares
  what they need. Nothing else comes in.

For example, `only: {skills: [deploy]}` takes the deploy skill, the command it runs and
the agent it calls. The rest of the module stays out.

Sometimes `only` pulls in a required entry that you take from another module instead.
Leave it out with one `exclude` line beside the `only`.

### Leave out an entry of a delivered module

To use your version of an entry that a delivered module also ships, list the delivered
module by its name with `exclude` alone:

```yaml
harness:
  extends: {git: https://github.com/acme/harness, ref: v2.4.0, stack: nextjs}
  target: {runtime: claude}
  modules:
    - name: core               # a module of the stack you extend
      exclude: {skills: [workflow-analyze-request]}
    - name: app                # ships skills/workflow-analyze-request too
      source: {path: ./harness}
```

The compose leaves the delivered `workflow-analyze-request` out of `core` and takes the
one in `app`. An exclude lists the skill by its full name, with the prefix.
`qory harness inspect` lists `core  skills/workflow-analyze-request` under **Excludes**,
and the skill from `app` under **Entries**. The report, `.qory/harness-report.json`,
records the same.

The rules:

- Use the name the delivered stack lists the module under: its `name`, or the
  `module` its source selects. A module that the stack lists by a `path` or `git`
  source alone cannot be reached this way: rename your entry instead.
- The entry contains `name` and `exclude` only. A `source`, `only`, `variant` or `link`
  fails the compose.
- The exclude lists entries of the kinds the stack's `extending` block lets your modules
  ship, and files under its `extending.files` prefixes. The delivered runtime hooks,
  MCP servers, instructions, settings and variables stay as they are.
- An entry the delivered module does not compose fails the compose, `Remove skills/x
  from the exclude of module core in qory.yaml.`.

Without the exclude, the two skills collide, and the compose fails, exit 3. Its example
keeps the delivered skill and has the `exclude` for `app`.

### Add a step to a delivered workflow

To add a step to a workflow of the stack you extend, list a workflow hook under
`harness.hooks`. You copy no workflow, and the workflow's files do not change. A workflow
hook has one of three kinds: a `check` hook reports pass or fail, a `review` hook runs an
agent that reviews the work, and an `enrich` hook writes notes for the agents that start
after it.

Commit a hook's program before you compose. The hook runner runs the file as committed
in git, so the compose reads the program from the commit at HEAD of your checkout. An
untracked or ignored program fails the compose with exit 2:

```
Commit the program of hooks[0].run: a hook runs the file as committed in git.
  hooks[0].run, scripts/check-licences.sh, has no file in the commit at HEAD of the checkout.
```

```yaml
harness:
  extends: {git: https://github.com/acme/harness, ref: v2.4.0, stack: software}
  target: {runtime: claude}
  hooks:
    - {at: after-review-round, kind: check, run: scripts/check-licences.sh}
    - {at: after-review-round, kind: review, agent: licence-reviewer, required: false}
```

A run from a run code reads the programs from `target_version`, the commit its harness comes
from, or, when the run has none, from the commit its fetch checked out. It never reads them
from the work item's branch, and session 1's compose checks them in that same commit. Commit
a program on the branch that `target_version` comes from: one that only the work item's
branch has stops the run. The line then has that commit:

```
Commit the program of hooks[0].run: a hook runs the file as committed in git.
  hooks[0].run, scripts/check-licences.sh, has no file in the commit 5d41402abc4b, which the run reads the hooks' programs from.
```

A later session that composes the harness file from `target_version` does not check the
programs again: session 1 checked the same programs in the same commit.

The stack you extend sets where a workflow hook may go. Each of its workflows lists its
hook points under `hook_points`, with the kinds each point takes, and `extending.hooks`
sets the limits: 3 workflow hooks per point, 10 per workflow and 10 minutes per hook when
the stack sets no other. A stack without `extending.hooks` takes no workflow hook.

Each workflow hook has:

- `at`, a hook point of the stack you extend,
- `kind`, `check`, `review` or `enrich`, one that the point takes,
- `run`, a program in the checkout by its path from `qory.yaml`, with its arguments
  after it. The program is a file in the commit at HEAD, or, in a run from a run code,
  in the commit the run reads the programs from. Neither it nor a folder on its way may
  be a link, since the hook runner runs the file as committed in git,
- or, in place of `run`, `agent`, an agent that a module of your harness ships; a
  `review` hook runs an agent,
- optionally `name`, unique at its point; `required`, `true` when left out; and
  `timeout`, whole seconds of 1s or more, at most the stack's.

A key you write with an empty value or null, such as `run: ~`, fails the compose; leave
the key out instead.

The compose writes `hooks.json` into the home, with each program by its path in git from
the root of the checkout. When the `qory.yaml` that lists the workflow hooks is in a folder
above the checkout, one that covers several repositories, each program has to be inside
the checkout you compose: `app/scripts/check.sh` from that folder is `scripts/check.sh`
in `hooks.json`, and a program of another repository fails the compose of `app`.

A workflow hook at a point the stack does not declare, of a kind the point does not take,
or over a limit fails the compose with exit 2. The first line of the message is the fix,
and the second the cause:

```
Set hooks[0].at to a hook point of the base stack.
  The base stack software@4b8e2f1a9c7d declares after-plan, after-review-round; after-merge is not one.
```

A workflow hook is not a runtime hook, a module's `hooks/<file>`, which the runtime runs
and a module of yours never ships. The full rules are in
[§Workflow hooks](../contracts/harness/v1/README.md#workflow-hooks) of the format.

## The composed tree

The composed tree lives in the **home**, `.qory/harness`. The home has one directory per
runtime.

Most of the home is symlinks to files in modules: every skill, agent, command and hook.
The Codex directory, `codex`, contains copies of the skills instead, as folders and
regular files, because Codex 0.167.2 skips a `SKILL.md` that is a link.
A home outside the checkout contains copies instead for a module that lies in the checkout.
The home of a walled run contains copies for every module, of the files the stack selects.
The home of a run whose documents set `harness_hidden: true` contains copies for every
module too, and no link: see [A hidden harness](run-code.md#a-hidden-harness).

Beside the links are generated copies. Each is joined from the modules' fragments:

- `AGENTS.md`, at the root of the home,
- `roles.json`, at the root of the home, when the harness has a role: each role and each
  member of a group role, with the agent that fills it,
- `role-notes.json`, at the root of the home, always: each note with its roles, paths,
  module and layer, as [Notes](#notes) describes it,
- the instruction file each runtime wants,
- its settings,
- its MCP file.

### Editing a module

An edit to a module's file is live, through the link. In a home outside the checkout, a
module that lies in the checkout is copied, so an edit there reaches the home on the next
compose. An edit to a skill reaches the copy in `codex/skills` on the next compose too.

An edit to a module's instruction section or a settings fragment is not. The merged copy
is generated. It stays as it was until the next compose.

`qory harness compose --check` compares the home with what the stack and modules define.
It exits 6 when a merged copy, a copied module or a copied Codex skill is behind. That is
the check a CI job runs.

### Links in the checkout

The checkout contains links too:

- `.claude` is a real directory with one symlink per entry. So Claude Code's
  `settings.local.json` stays beside them.
- `.claude/rules` is a real directory in the same way. It contains
  `qory-harness.md`, a symlink to the home's `AGENTS.md`, and the rules the modules
  ship. Rules your repository keeps there stay. Claude Code loads the instructions as
  this rule, beside your repository's `CLAUDE.md`. Claude Code 2.1.277 or later also
  reads your repository's `AGENTS.md` when the repository has no `CLAUDE.md`. qory
  writes no `CLAUDE.md`.
- `.mcp.json` and a root `AGENTS.md` are symlinks.

A tool that walks the tree has to follow the links:

- `find` needs `-L`.
- `grep -R` needs care when its operand is a symlink without a trailing slash. BSD grep
  on macOS reads nothing. GNU grep on Linux follows the link. Neither reports an error.
  Pass the directory with the slash, `grep -R pattern .claude/`, or use `-R -L`.
- `rg` needs `--follow`.

### Out of git

`git status` does not show the tree. Every path `qory` writes is listed in
`.git/info/exclude`. Every worktree of a repository shares that file.

## A home outside the checkout

The tree can also live outside the checkout. Whatever composes it owns it: a workflow, or
a launcher. The checkout then contains nothing of it:

- no link,
- no `.qory`,
- no exclude line.

So a tracked `harness/` directory is no collision. A pull is an ordinary pull.

`--home <dir>` defines the directory. So does `harness.home` in your `qory.yaml`.
Every checkout and worktree gets a separate home under it.
A walled `qory run`, and a run with a run key, composes into such a home when neither sets
one, under `qory/homes` in your cache directory, and stops on a home inside the folder it runs in:
see [Running a session](run.md#what-qory-run-does). A walled run writes no link into the folder,
whatever `harness.links` sets. On any other compose with a home outside the checkout,
`harness.links: checkout` stops with `harness.links: checkout needs the home inside the checkout`.

A folder that is not a git working tree composes only with such a home, named after the
folder. If the home is inside such a folder, `qory harness compose` stops with exit 2. Run
`git init` in the folder, or set `--home` or `harness.home` outside it.

Each tool takes such a home from its command line or environment.
`qory harness launch` prints the command:

```sh
qory harness compose --home ~/.cache/qory/homes
eval "$(qory harness launch --runtime claude --home ~/.cache/qory/homes)"
```

For Claude Code, the command passes:

| Flag                          | What it carries                                                   |
| ----------------------------- | ----------------------------------------------------------------- |
| `--plugin-dir`                | a plugin the compose renders                                      |
| `--settings`                  | the permissions, hooks and model                                  |
| `--mcp-config`                | the servers                                                       |
| `--append-system-prompt-file` | the instructions                                                  |
| `--setting-sources user`      | no `.claude` of the checkout, or of a directory above it, is read |

The other tools:

| Tool     | Takes                                      |
| -------- | ------------------------------------------ |
| Cursor   | the same plugin as Claude Code             |
| Codex    | the tree, as its `CODEX_HOME`              |
| OpenCode | the tree, as its `OPENCODE_CONFIG_DIR`     |
| Copilot  | the skills and agents, through `--add-dir` |
| Amp      | its settings file                          |
| Gemini   | its settings file                          |

The [contract](../contracts/harness/v1/README.md) lists what each tool takes from outside,
and what it reads from the checkout.

### What `qory harness launch` prints

The command is one line, quoted for a POSIX shell. A launcher runs it as it is, with
the launcher's arguments after it:

```sh
cd <checkout> && eval "$(qory harness launch --runtime claude)"
```

- The line is the tool's launch template: the program, the arguments that hand it the
  home's files, and the variables it takes them from. `${dir}` in a template is the
  tool's directory in the home.
- The line also sets the harness's variables, through `env`. No settings file holds them:
  - `QORY_HARNESS_HOME`, the home, comes first.
  - Then the fixed ones, which qory sets. These are the template's variables.
  - Then the defaults: what an author wrote. These are `env` in `qory.yaml`, the `env` of
    `harness.launch.<runtime>`, the `env` a settings fragment sets, Claude Code's
    `settings.json` `env` and Codex's `shell_environment_policy.set`, and what the modules
    export: a path in the home, or an absolute path, used as written.

  `env` in `qory.yaml` over a module's export replaces its value.
  `qory harness inspect` lists each variable with where it comes from.
- A module's `env` may set a variable to an absolute path, used as written, such as
  `npm_config_store_dir: /tmp/pnpm-store`, so that a tool keeps its store outside the
  checkout for the set-up and the session. The launch sets that path, never joined to the
  home. An absolute path adds little to what a module can do: a module could already point
  a variable at a path inside itself, and its hooks run code. A value that is neither a
  path inside the module nor an absolute path, such as `../other`, fails the compose.
- A module's `env` also fails the compose for two kinds of name, whatever the value. A
  run never passes a name of Forager's deny list, such as `PATH`, `HOME` or
  `NODE_OPTIONS`, to the agent or the set-up. Any `LD_` name, `NODE_PATH`, `BASH_ENV` and
  `ENV` change the code that programs load.
- A tool's flags may move. Then `harness.launch.<runtime>` in your `qory.yaml` changes
  the command, the arguments or the variables.
- A group of arguments for a file the compose did not write is left out, such as
  `mcp.json` without a server.
- The home is found the way compose finds it: from `--home`, `harness.home`, or the
  checkout you stand in. The paths are absolute, so the line works wherever the home is.
- A tool that reads its harness from the checkout alone has no launch template.
  `qory harness launch` says so.

`--json` prints the command, the arguments and all those variables as one JSON object. It is
for a launcher that starts the program without a shell. Under `addresses`, it lists the
name the session gives each composed agent, skill and command, per kind. A role is
listed beside them, as the entry that fills it, from a `bind` or a module's `provides`. A
group role is not listed; its members are, as agents.

- For Claude Code, the plugin prefixes every name: `harness:<name>`.
- For the other tools, the name is the one the module wrote.

`--address <kind>/<name>`, such as `skills/deploy`, prints that one name alone. A launcher
uses it to build its first prompt from an entry point, such as `/harness:implement`.

## Flags of compose

| Flag                            | What it does                                                                                 |
| ------------------------------- | -------------------------------------------------------------------------------------------- |
| `-f <stack>`                    | Compose this `qory-stack.yaml`, `qory.yaml` or `harness.yaml` instead of the one found.      |
|                                 | When the checkout's document extends a stack, this one is its base.                          |
|                                 | `-f <https URL>#<ref>:<folder>` composes the stack in that folder of a git repository.       |
| `--dry-run`                     | Build the harness in a temporary folder and print the report. Write nothing.                 |
|                                 | A dry run takes no hold on the home and writes nothing there. So it does not show what stops |
|                                 | a compose at those steps, such as a file where a link would go or a run that uses the home.  |
| `--runtime claude,codex`        | Render for these runtimes instead of the document's.                                         |
| `--model opus`                  | Write this model instead of the document's.                                                  |
| `--effort high`                 | Run the main agent at this effort value. The runtime's descriptor lists its place and the    |
|                                 | values it takes: for claude, `--effort` with `low`, `medium`, `high`, `xhigh` or `max`.      |
| `--tier light=claude-haiku-5-5` | Give agents whose model is `${qory:light}` this model. Repeat it for each tier.              |
| `--tier-effort light=low`       | Give agents whose model is `${qory:light}` this effort value, beside `--tier light=<model id>`. |
|                                 | Repeat it for each tier.                                                                     |
| `--force`                       | Replace a tracked, unmodified file where a link goes. `git checkout --` restores it.         |
| `--update`                      | Re-fetch every git source, tags included.                                                    |
| `--check`                       | Exit 6 when a file or link of the home, or a variable a launch sets, differs from the stack, |
|                                 | the modules and `qory.yaml`. Write nothing. The checkout's links and the rest of the report  |
|                                 | are not compared.                                                                            |
| `--home <dir>`                  | Compose under a directory outside the checkout. Write nothing into the checkout.             |
| `--no-links`                    | Write no link into the checkout. With the home at `.qory/harness`, compose still writes      |
|                                 | the `/.qory` exclude line.                                                                   |

`--effort`, `--force`, `--update` and `--no-links` have keys in `qory.yaml` too:
`harness.effort`, `force`, `update` and `harness.links: none`.

A link never takes the place of a path `qory` did not write unless you say so. The
compose stops with exit 4. The refusal starts with the compose that keeps the path as it
is, names the path, and says whether `--force` replaces it:

```text
✗ To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links
  harness is a tracked directory, not a link qory wrote.
  A previous compose replaced it (the report lists it as replaced); it has been restored since.
  It has no local changes, so --force would delete it again and write a link in its place.
  Until git checkout -- harness restores it, git status lists it as changed.
  To keep it on every compose, set harness.links: none in qory.yaml.
```

The compose with `--no-links` leaves the path and its changes as they are, and removes the
links that the stopped compose wrote. The home stays at `.qory/harness`. When you gave
`-f <stack>`, `--runtime`, `--model`, `--effort`, `--tier`, `--tier-effort` or `--home`,
the printed compose has them too. A plain `qory harness launch` works after it. Give
`qory harness compose --check` the flags you gave the stopped compose: a plain `--check`
exits 6 when the flags changed what the compose wrote, such as after `--runtime`,
`--effort` or `--tier`. A later compose without `--no-links` stops at the path again.
Unless `harness.links: checkout` is set, each later `qory run` with no wall writes no
links either, until a plain compose writes them.
With `harness.links: none` set, every compose keeps the path with no flag. The last line
of the refusal names the file to set it in: the checkout's `qory.yaml`, or, under
`extends`, which leaves that file's harness keys out, your file, such as
`~/.config/qory/qory.yaml`. When a file sets `harness.links: checkout`, the line names
that file: `To keep it on every compose, change harness.links: checkout to
harness.links: none in ~/.config/qory/qory.yaml.`

`--force` replaces only a path git can restore: it deletes the path from the working
tree and writes the link there. Until `git checkout -- <path>` restores it, `git status`
lists the path as changed: a directory's files as deleted, a file or a link as changed.
A commit of every change then deletes a directory's files from the repository, because
`.git/info/exclude` lists the link; a file becomes the link. A path git does not track,
or one with changes, is refused under `--force` too. The refusal says why and names the
changed files. After you commit those changes, `--force` deletes the committed files from
the working tree in the same way.

## Tiers

An agent in a module sets `model: ${qory:light}`, `${qory:balanced}` or `${qory:thinking}` in place of a model id. You map each tier to a model id with `--tier`, `harness.tiers` in your `qory.yaml`, or `harness.tiers` in the repository's `qory.yaml`, in that order of precedence. A tier with no map leaves the agent on the main model.

A tier's entry may also set an effort value: `{model: claude-opus-5-5, effort: max}` in `harness.tiers`, or `--tier thinking=claude-opus-5-5 --tier-effort thinking=max` on the command line. The entry comes whole from one of the three places, so `--tier-effort` needs `--tier` for the same tier. In a claude agent, an entry with no effort leaves the effort the agent's file sets. For the other runtimes, qory writes no effort from the agent's file.

The session's effort is the effort the runtime's session runs at; qory passes `--effort` to claude only.

qory writes a tier into these keys of each runtime's agent file:

| Runtime                 | Model                                  | Effort                                                                   |
| ----------------------- | -------------------------------------- | ------------------------------------------------------------------------ |
| claude                  | `model`                                | `effort`: `low`, `medium`, `high`, `xhigh` or `max`                      |
| copilot                 | `model`                                | `reasoning-effort`: `minimal`, `low`, `medium`, `high`, `xhigh` or `max` |
| codex, composed alone   | `model`                                | `model_reasoning_effort`: `none`, `low`, `medium`, `high`, `xhigh`, `max` or `ultra` |
| cursor, opencode, goose | `model`                                | none: the agent runs at the session's effort                             |
| codex beside another runtime, gemini | none: the agent runs on the main model | none                                                        |
| amp, `any`              | no agent files                         | no agent files                                                           |

For claude, copilot and codex composed alone, an effort outside the runtime's values stops the compose with exit 2. For cursor, opencode and goose, the compose prints a `skipped` row for a tier's effort, with the agents it concerns, and for gemini a `skipped` row for a tier's model.

Codex gets the tiers only in a home composed for codex alone. One tier map serves every runtime of a home, so in a home composed for claude too, a Codex agent would get a Claude model id. A home composed for codex and another runtime, at once or by an earlier compose that the home keeps, writes no tier into the Codex agents and prints the `skipped` row for codex:

```text
skipped  tier thinking for codex  (qory writes tiers into codex agents only in a home composed for codex alone; agent planner runs on the main model)
```

A Codex agent with no tier gets no model and no effort from its file.

## Agent tools on Codex

An agent's `tools` key limits what the agent can use on Claude Code. An agent with no `tools` key can use every tool.

On Codex, qory writes `[features]` with `shell_tool = false` into the agent's file `agents/<name>.toml` when the agent has a `tools` key that lists none of `Read`, `Grep`, `Glob`, `Bash` and `PowerShell`. That agent has no shell. An agent with no `tools` key keeps the shell. An agent whose `disallowedTools` key lists `Bash` has no shell either, so it reads no files on Codex. Codex 0.149.0 or later reads this setting.

Codex reads files through the shell, so an agent that lists `Read`, `Grep` or `Glob` can also run commands on Codex. A rule such as `Read(./docs/**)` or `Bash(git:*)` does not limit it there. A reviewer of a review session, a member of a group that the `review_group` of a workflow names, is the exception: in that session, in a run on a machine, it has no shell on Codex, and reads files with the tools of [`qory_review`](run-runtimes.md#a-limited-session-on-codex). What limits any other agent is the same as for the session that starts it: behind a wall, the container, the read-only checkout of a run or an agent hook that only reads, and the harness's hooks; without a wall, Codex's sandbox and the harness's hooks.

Codex has no setting for any other tool of an agent. An agent without `Write` or `Edit` in its `tools` key can still write files with Codex's `apply_patch` tool, because Codex cannot turn that tool off for one agent. An agent's file [cannot set the agent's sandbox](https://learn.chatgpt.com/docs/agent-configuration/subagents) either.

## Agent tools on Copilot CLI

On Copilot CLI, an agent with `writes: []` gets no tool that edits files. An agent whose `tools` is missing, has no value, or is `*` still gets every tool there.

## Hooks on Codex

Codex reads hooks from `hooks.json` and from the `hooks` table of `config.toml`. A module ships them in `settings/codex/hooks.json` or `settings/codex/config.toml`.

- **A run without a wall.** Codex runs a hook of `$CODEX_HOME` only when `hooks.state` in `$CODEX_HOME/config.toml` has the hook's hash, and skips it with no error otherwise. qory writes a `trusted_hash` for each `command` hook into the `config.toml` of the home's `codex` folder, keyed by `<home>/codex/<file>:<event>:<group>:<hook>` with every link in the path resolved and each name in the case on disk, as Codex resolves `CODEX_HOME`. qory starts Codex without `--dangerously-bypass-hook-trust`, which would also run hooks that the agent writes.
- **A walled run.** qory binds every hook of both files in `/etc/codex/hooks.json`, read-only, where Codex runs it with no hash. In a review session and in the session that writes the locked checks, a `PreToolUse` hook must be a `command` hook, and one that changes a call refuses it. See [A limited session on Codex](run-runtimes.md#a-limited-session-on-codex).

qory stops every Codex run, walled or not, before the agent starts, when its Codex arguments before `--` contain `--dangerously-bypass-hook-trust` or `--trust`, set the `hooks` table, the `projects` table or the feature `hooks`, `codex_hooks` or `unified_exec_tty` with `-c` or `--config`, or turn one of those features on or off with `--enable` or `--disable`. See [Codex arguments that stop a run](run-runtimes.md#codex-arguments-that-stop-a-run).

Three limits apply to a run without a wall:

- An `mcp_tool` hook gets no hash, so Codex skips it. The compose prints a row for each:

  ```text
  skipped  hooks.PreToolUse[0].hooks[0] in config.toml for codex  (qory writes no trusted hash for an mcp_tool hook; Codex skips it in a run without a wall)
  ```

- A `command` hook with U+2028 or U+2029 in its command, its `statusMessage` or its group's `matcher` gets no hash either, and the compose prints a row for it with the reason `qory writes no trusted hash for a hook with U+2028 or U+2029`.

- If `harness.launch.codex.env` sets `CODEX_HOME`, Codex reads a home other than the one in the keys of the hashes, and skips every hook with no error. Leave `CODEX_HOME` to qory.

qory's `config.toml` also sets `features.unified_exec_tty = false`, in a walled run too. A shell that the agent starts with a terminal takes later commands through `write_stdin`, for which Codex runs no `PreToolUse` hook; with this setting, Codex starts no shell with a terminal. A Codex agent cannot start an interactive shell.

qory's `config.toml` also sets `web_search = "disabled"`, in a walled run too. Without the key, Codex 0.169.0 turns web search on: cached, or live in a run with `--sandbox danger-full-access`, such as a walled run. A fragment that sets `web_search` fails the compose.

## Removing the harness

`qory harness remove` removes the composed tree and its links from the checkout. A home
in the checkout goes with the whole `.qory` directory, also `.qory/artifacts` and
`.qory/work-item.json`.

- A home outside the checkout is removed with its report. The checkout is not touched:
  nothing was written there.
- `--runtime <name>` removes that runtime's links and directory, and `inputs.json`,
  `outputs.json` and `key-shapes.json` from the home: a file that a run left there, such
  as a run that was killed, makes `qory harness compose --check` report the home as stale.
  The rest stays composed. While other runtimes stay composed, a folder at the home's
  `inputs.json`, `outputs.json` or `key-shapes.json` stops the remove before it removes
  anything, with exit 4 and
  `Remove the folder <path>, then run the command again.` For the last composed runtime,
  it removes the whole home, as above.

## The qory.yaml files

Every setting has a default, so every file is optional.

- **The repository's file** is committed. It holds what the repository decides: its
  stack, and what a [worktree](worktrees.md) needs. It may be called `harness.yaml`
  instead, a name that does not mention the tool that reads it.
- **Your file**, in `~/.config/qory` (or `$XDG_CONFIG_HOME/qory`), defines how `qory` runs
  on this machine, for every repository.
- **A file in a directory above the checkout**, one you own, holds choices for every
  checkout below it.

They apply in this order, each over the one before it:

1. yours,
2. those above the checkout, the farthest first,
3. the repository's file.

A command-line flag overrides every file. `qory config` shows every setting and the file
it came from.

### Writing them

`qory setup repo` writes the repository's file into the current directory:

- the repository's stack, with one runtime and one module,
- every key a repository commits, shown,
- that module under `harness/`, with its manifest and `AGENTS.md`.

A stack already there, in `qory.yaml` or `qory-stack.yaml`, is kept. So is every file
already there.

`qory setup machine` writes yours, with every key at its default. A file already there is
kept. It holds:

- the runtime and model to compose for, instead of the document's,
- `force` and `update`,
- where a worktree goes, and what it is called,
- the git timeout and cache,
- environment variables, which every launch sets, but a name the runtime's launch
  template sets.

The reference, one page per command, is under [commands](commands/qory.md).

## The format

The stack, the module manifest, `qory.yaml`, the composition rules and the runtimes are
specified in [contracts/harness/v1](../contracts/harness/v1/README.md). It has JSON
schemas, and the fixtures the test suite runs.
