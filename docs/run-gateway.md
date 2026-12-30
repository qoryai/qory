# Through a separate gateway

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

## The run key

A run's starter gets the run key from Qory Apiary with `qory run register`, and gives it to
the job: see [For a starter](run-server.md#for-a-starter). It names the run and the gateway. `qory run`
takes it from the descriptor `--run-key-fd` names, or from `QORY_RUN_KEY`, or redeems a run
code for it ([The run key from a run code](run-code.md#the-run-key-from-a-run-code)):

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
starter](run-server.md#for-a-starter). Behind a gateway, run the agent with a wall.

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
wall](run-runtimes.md#claude-code-behind-a-wall). A run through `gateway.server.via` goes through the
gateway that its run key names, and keeps the checkout rules of a run you start yourself:
it gets none of these flags, and qory reads the checkout's `qory.yaml` as for a run
without a run key.

These checks guard against what the run's image and the repository's files leave in place: a
configuration folder, managed settings or variables that change what Claude Code does. A
harness home inside the folder the run runs in, where the repository decides what is
there, stops every walled run and every run with a run key before the compose, see [What `qory run`
does](run.md#what-qory-run-does).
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

## A machine with a separate access key, behind a gateway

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
| `no_default_gateway`, `gateway_not_serving`, `gateway_without_key` | as for [`qory run register`](run-server.md#for-a-starter), said of this machine's node |

## What is refused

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
  setup's](run-settings.md#the-agents-variables-and-the-setups)
- `--run-key-fd <n>: the standard output and error carry no run key; name 0 for stdin, or
  a descriptor of 3 or above`, `--run-key-fd <n>: more than a run key`, and `--run-key-fd
  <n>: <err>` for a descriptor qory cannot read

A machine with a separate access key, behind a gateway, registers each run itself, so a run key given to
it is refused by the same lines.

A run that ended before its runtime started says `✗ the run did not start: it has ended
already`.

## How a run ends there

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

## Resending through the gateway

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
