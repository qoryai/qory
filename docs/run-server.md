# Runs and Qory Apiary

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
  variables](run-settings.md#a-runs-variables).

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
wall](#an-access-key-needs-a-wall) and [The run key](run-gateway.md#the-run-key).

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
| `node_uses_gateway` | the machine's node goes through a gateway, and `gateway.server.via` is not set: set it, or set the node to "Direct" in Qory Apiary. See [A machine with a separate access key, behind a gateway](run-gateway.md#a-machine-with-a-separate-access-key-behind-a-gateway) |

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
[A machine with a separate access key, behind a gateway](run-gateway.md#a-machine-with-a-separate-access-key-behind-a-gateway).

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
gateway, run the agent with a wall. See [The run key](run-gateway.md#the-run-key).

When the job is done, or to stop it: `qory run end "$run_id" --outcome failed --reason
checks_failed`. Without `--outcome`, the run is cancelled, with no outcome given. A run has
one outcome. See [How a run ends there](run-gateway.md#how-a-run-ends-there).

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

## Runs started by another system

A system that starts runs sets their id and labels, and says what each is
about. Start these runs with a wall: see [When to run without a
wall](run.md#when-to-run-without-a-wall).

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
