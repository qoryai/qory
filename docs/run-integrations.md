# Tools and integrations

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
