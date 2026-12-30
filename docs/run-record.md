# The record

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
copy](run-push.md#a-run-that-may-write-works-in-a-copy).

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
   program](run-runtimes.md#the-runtimes-program)).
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
   wall](run.md#the-wall). The setup and the agent then start from that image.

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
works in a copy](run-push.md#a-run-that-may-write-works-in-a-copy). The step's log has the lines of the git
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

## Resending a run's record

`qory run resend <run-id>` sends a run's record to the server `forager.yaml` defines. It
is for a run whose Forager process died, or whose server was away. End a job with it, whatever
happened before it. Behind a gateway, it sends the record to that gateway, with the run key:
see [Resending through the gateway](run-gateway.md#resending-through-the-gateway).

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

## Secret values in qory's lines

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
  only (see [Key shapes and credential names](run-settings.md#key-shapes-and-credential-names)).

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
check for keys before the push](run-push.md#the-check-for-keys-before-the-push).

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
