# Settings of a run

## forager.yaml

One optional file defines what Forager does on this machine:
`~/.config/qory/forager.yaml`. It lives beside your `qory.yaml`, and nowhere else. So a
repository cannot set it. It has five sections beside `apiVersion`: `gateway`, the
proxy's policy, the server, the credentials, the tools, the integrations and the limits of
each run; `session`, this instance and what applies to every run; `wall`, the
container; `pool`, what a node pool runs by (see [Runs of a node pool](run-pool.md#runs-of-a-node-pool));
and `mask`, the key shapes to mask beside the default ones. The file also has two keys beside
`apiVersion`: `machine`, the adapter that made this machine, and `credential_variables`,
the variables of a session that hold a credential. [Key shapes and credential
names](#key-shapes-and-credential-names) describes `mask` and `credential_variables`. `gateway.listen`, `gateway.tls` and
`gateway.server.enrolment_code_file` are `qory gateway`'s: `qory run` does not use them, and stops with an error when
`gateway.server.enrolment_code_file` is set. See [the gateway as a service](gateway.md).

`gateway.server.via` reaches the server through a gateway, on a machine whose node goes
through one; a runner whose starter registers its runs needs no such setting: see
[Through a separate gateway](run-gateway.md#through-a-separate-gateway).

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
  image: example.com/agent@sha256:…     # your toolchain, FROM Qory's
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
lines](run-record.md#secret-values-in-qorys-lines)). Forager's mask package lists the default shapes.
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
  response](run-code.md#what-the-run-takes-from-the-response)), so the harness's checks match keys of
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

## Time limits

A denied connection is recorded, and the session goes on. Only a time limit or an
inactivity limit you set ends a session (see [The inactivity limit](#the-inactivity-limit)).

Set the time limit with `--timeout 5h30m`, or with `session.run.timeout`. The limit counts from the
agent's start, so it covers the agent's session alone: not the steps before the agent's
start, which have a separate limit of 30 minutes, and not the full suite's after step (see [The full
suite](run-checks.md#the-full-suite)). When the limit is reached:

- the runtime is stopped,
- `dev.qory.run.exited` records the limit as the reason,
- `qory run` exits 124, as `timeout(1)` does.

The steps before the agent's start, from the run's open to the join, may take 30 minutes
together: the fetch of the run's repositories, the compose, the install of the runtime, the
copy, the fetch of the run's image, the hooks at session 1's start, the setup commands and the
record of what they changed. No setting changes this limit. When it is reached, the step that
is running stops, the runtime does not start, `dev.qory.run.exited` records `cancelled` with
the reason `timeout`, and `qory run` exits 124 with a line that names the step (see [What `qory run`
does](run.md#what-qory-run-does)). The compose stops at the limit too: qory stops the git command
that fetches a source of the harness. Setup commands that run inside the agent's container, with
`wall.setup: inside`, run in the join, so the session's time limit covers them in place of
this one. The fetch and the build of a run that builds its target's image each have a
separate limit, and do not count in this one: see [The build of the target's
image](run-target-image.md#the-build-of-the-targets-image).

A walled write run in a copy can run past the limit: its setup removal has up to 2 minutes, and its git session
up to 5 minutes, plus a minute for each 20,000 files, folders and links in the copy and a minute for each 2 GiB
its files take on disk, at most 60 minutes.

`--timeout 0` lifts the limit `forager.yaml` sets.

A run from a run code takes the time limit of its session only from Qory Apiary, as
`time_limit_minutes` in the run's documents, counted from the agent's start as for any run. When the workflow
declares `before_session`, the limit counts from the first step before the session, and the
session gets what the steps left (see [The steps before the
session](run-checks.md#the-steps-before-the-session)). Each session of a run of several sessions,
session 1 included, takes it from its next-session answer (see [A run of several
sessions](run-code.md#a-run-of-several-sessions)). Qory Apiary writes it
from the Time limit of the run's workflow on the Workflows page, and writes 180 minutes for
a workflow with no Time limit. Documents with no `time_limit_minutes` give the session no
time limit: qory sets none, and a stack sets none. At the limit the session stops as
any run stops at its limit, and the steps after the agent's exit still run: the full
suite's after step (see [The full suite](run-checks.md#the-full-suite)) and the push step of a write run
(see [The push step of a write run](run-push.md#the-push-step-of-a-write-run)). `--timeout` stops the
run with exit 2, and `session.run.timeout` does not apply to it (see [The run key from a run
code](run-code.md#the-run-key-from-a-run-code)).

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
  record](run-record.md#the-record)).

A value of `session.run.inactivity` that is no duration above zero stops `qory run`, exit 2,
before anything starts: `Set session.run.inactivity to a duration above zero, such as 5h30m
or 30s.`, then, for the value `90`, `"90" is not a duration above zero.` qory prints the
value only when it has at most 32 characters, each a digit, `.`, `-`, `+` or a letter of a
unit (`n`, `s`, `u`, `m`, `h`); for any other value the line is `The value is not one.`

In a run of one session, `qory run` prints the line as the run ends, and exits with the
runtime's exit status, or 1 when a signal ended the runtime or it exited 0. In a run of
several sessions, the next-session request says `failed`, and the line comes before the
next session starts, or as the run's last line when no session follows, with the same exit
status (see [A run of several sessions](run-code.md#a-run-of-several-sessions)).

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

## Hosts a module declares

A module declares the hosts it reaches, under `egress` in its manifest. The compose
unions them into the report, together with the hosts the runtime declares.

Forager reports them as `harness_hosts` in `dev.qory.run.policy_applied`, for a
receiver to compare with the policy. They decide nothing. The policy alone defines what
the runtime reaches.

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
2. The server's run configuration. See [The server](run-server.md#the-server). Its session secrets,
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
wall](run-server.md#an-access-key-needs-a-wall).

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
  has](run.md#credentials-the-agent-never-has).
- `remove AGENT_ANTHROPIC_API_KEY from --env: the gateway gives the agent its model key`,
  then `Without a run key, define a model key under gateway.credentials in forager.yaml.`,
  for a rest that the deny list lists as a model key. See [The model key](run.md#the-model-key).

qory refuses such a name in `wall.env` as it reads `forager.yaml`, whatever the wall. The
refusal has the same fix, with `wall.env[<n>]` in place of the name, then a line that
contains the entry as written and the cause, then, for a forge token or a model key, the
`Without a run key` line, then the file:

```
Remove wall.env[1].
  It is AGENT_PATH, and wall.env never sets PATH.
  wall.env is in ~/.config/qory/forager.yaml.
```
