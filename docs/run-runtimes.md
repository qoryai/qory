# Claude Code, Codex and other runtimes

## Runtimes

`qory run` runs whichever runtime it composes the harness for. Nothing in `forager.yaml`
is particular to one runtime.

Forager's session reads what it needs to know about a runtime from a **descriptor**. A
descriptor is a file of data, in the format of the [Forager
contract](https://github.com/qoryai/forager/blob/v0.7.0/contracts/forager/v1/README.md#the-runtime).
It says:

- how the runtime's hooks are installed,
- what its output means as events,
- which signal asks it to stop,
- which variables hold its model key: see [The model key](run.md#the-model-key).

Forager ships the descriptor for Claude Code. `~/.config/qory/runtimes/<runtime>.yaml`
describes another runtime, or replaces the one shipped.

A runtime that nothing describes still runs. The run, its log and its egress are
recorded. The session's events are not.

### The runtime's program

Every run of a runtime whose Forager descriptor has an `install` block, Claude Code, the
runtime `claude`, and Codex, the runtime `codex`, walled or not, installs the runtime's
program on the machine before its session starts: in the compose step, after the
compose, and before the image step. A run of another runtime installs nothing. qory
reads the block in Forager's `runtimes.json`: `install.source`, the npm package and the
dist-tag of its newest version; `install.platforms`, the package and the version suffix
of each platform's build, in the order written; and `install.layout`, the program's
path, and for Codex the folder that qory extracts whole and the files that folder must
contain, by platform where a platform's files differ. A descriptor in
`~/.config/qory/runtimes` does not change the block. The agent image contains no
runtime.

The build is the one for the platform the session runs on. A walled session runs in a
container, also on a Mac, so it gets the Linux build for the machine's processor,
`linux/amd64` or `linux/arm64`. A session with no wall gets the build for your machine:
on a Mac, `darwin/arm64` for Apple silicon and `darwin/amd64` for Intel.

A run of several sessions installs each runtime once, before the first session that runs
it (see [A run of several sessions](run-code.md#a-run-of-several-sessions)).

The session starts the installed program,
`<runtimes>/<runtime>/<version>/bin/<runtime>`, such as
`<runtimes>/claude/2.1.320/bin/claude`. A Mac build is in
`<runtimes>/<runtime>_darwin_<arch>/<version>/`, such as
`<runtimes>/claude_darwin_arm64/2.1.320/`, so on a Mac the walled and the unwalled runs
of one version each have their build. In the rest of this section,
`<runtimes>/<runtime>/` stands for that folder too. Behind a wall, Forager mounts the
version's folder read-only at `/qory/runtime/<runtime>`, so the agent starts
`/qory/runtime/claude/bin/claude` or `/qory/runtime/codex/bin/codex` and cannot change
it, and the session's `dev.qory.session.started` has the installed version as
`runtime_version`. Forager sets `DISABLE_AUTOUPDATER=1` for Claude Code, so it does not
update itself, and its launch of Codex turns off Codex's update check.

The version's folder of Codex is the whole folder
`package/vendor/<x86_64 or aarch64>-unknown-linux-musl/` of its npm build, or
`package/vendor/<x86_64 or aarch64>-apple-darwin/` for a Mac, in that folder's layout:
`bin/codex`, with `bin/codex-code-mode-host`, `codex-path/rg`, `codex-package.json` and,
in a Linux build, `codex-resources/bwrap` beside it, as npm's build places them. Behind a
wall, `codex exec` runs with `--sandbox danger-full-access` and
`--config approval_policy="never"`.

The program comes from the runtime cache of the instance's registry when the machine has
one, and from npm otherwise:

- A run that `qory run pool` starts installs from the pool's registry, the host of
  `pool.registry` in the pool's `forager.yaml`. `qory run pool` writes the host after the
  run code, see `--run-code-file`. The host is only letters, digits, `.` and `-`, with an
  optional port from 1 to 65535. `qory run pool` checks `pool.registry` when it starts,
  and stops before it claims a run when the host of the image name is another:

  ```text
  qory run: Set pool.registry to an image name on a host of letters, digits, . and -
  The registry's host is not a host of letters, digits, . and -
    with an optional port from 1 to 65535: "registry.example:0"
  ```

  With a registry, `qory run pool` also checks `gateway.server.url`, the address it writes
  after each run code as the instance's, and stops before it claims a run when the address
  is not `https`, or `http` on loopback, with a host and an optional port alone:

  ```text
  qory run: Set gateway.server.url in forager.yaml to an https URL of a host and an optional port alone
  The address of Qory Apiary is not an https URL of a host and an optional port alone:
    "https://bad_host.example"
  ```

  `qory run` takes the same host from the run-code file only. The registry's host decides
  which program of the runtime the agent runs, so the run-code file is as trusted as the
  code that runs.
- Any other run installs from the host of `pool.registry` in the run's `forager.yaml`.
  A run with no wall on a Mac installs from npm instead: the registry's runtime cache has
  the Linux builds alone.
- Without either, the run installs from npm, `registry.npmjs.org`.

A walled run, and a run from Qory Apiary, reads through the run's host proxy. A run on a
person's machine, with no wall and not from Qory Apiary, sends its requests directly
over HTTPS. A request follows no redirect, except that a request to npm follows one to
the same scheme and host.

A request waits at most 30 seconds to connect and 30 seconds to finish the TLS handshake,
60 seconds for the response's headers, and 60 seconds for the next byte of a response's
body. A run stops with the error of the request that waited longer,
for example:

```text
qory run: Run again
The download of claude 2.1.320 stopped:
  the response sent no byte for 1m0s
```

From the registry, with a token for `repository:shared/runtimes/<runtime>:pull`, `qory
run` reads, in this order:

1. `shared/runtimes/<runtime>:newest`, and the manifest of the run's platform by its
   digest;
2. `shared/runtimes/<runtime>:<version>`, the version in the manifest, which must have
   the same digest, and the manifest by its digest again;
3. the manifest's one layer, npm's tarball of the platform's build, by its digest, when
   the version's folder does not exist. For Codex, that is the tarball of
   `@openai/codex@<version>-linux-x64` or `-linux-arm64`.

The layer must match its size, its sha256 digest, and npm's sha512 checksum in its
annotation `dev.qory.runtime.integrity`. Its annotation `dev.qory.runtime.signatures`
contains npm's signatures of that checksum, a JSON array of `{"keyid": "<keyid>",
"sig": "<sig>"}` in npm's order, which qory checks as [npm's
signature](#npms-signature) says. The array has 1 to 16 entries, each with the members
`keyid` and `sig`, by those exact names, once each, and no other member: non-empty
strings, the `keyid` of at most 128 bytes with no control character, the `sig` of at
most 1 KiB. A layer without the
annotation, or with another form, stops the run with `Ask Qory Apiary's instance admin
to check the registry's runtime cache`. If the registry returns 503 or 429, or the request gets no
response, `qory run` sends the same request again after 2, 4 and 8 seconds, then every
15 seconds, or after the response's `Retry-After` up to 30 seconds. The registry returns
503 while it fills its cache of a new version. Only the end of the run
stops the tries: `qory run` sends the request again until the registry returns the file, or
until the steps before the agent's start pass their limit of 30 minutes, you cancel it
(SIGINT) or it gets SIGTERM. At the first
retry, and every 5 minutes after that, `qory run` prints one line on stderr, with the
status of the last response, or `no response`:

```text
qory run: registry.example.com has not returned Claude Code (503); check pool.registry
```

A run that ends while it waits ends as a run does before its session starts: at the limit
of 30 minutes with `the run was cancelled during the install of the runtime:` and exit
124, and at SIGINT or SIGTERM with `the run was cancelled: qory run got SIGTERM before
claude started` and exit 1.

When the connection breaks in the middle of a download through the run's host proxy, from the
registry or from npm, or npm sends no response, the install runs again after 1, 2 and 4
seconds, then every 8 seconds, for up to 2 minutes. `qory run` prints one line:

```text
qory run: a download failed; trying again for up to 2 minutes
```

When the registry returns 401 with a Bearer challenge, `qory run` gets a token from the
challenge's realm. The realm must be the token route of the Qory Apiary instance that
the run uses: the scheme, host and port of the instance's address, then the path
`/registry/token`. The instance's address is the `apiary <url>` line of the run-code file
for a run from a run code, which `qory run pool` writes from its `gateway.server.url`;
otherwise it is `gateway.server.url` in the run's `forager.yaml`. When a run has both, the
run-code file's line is the address, and it has no path: an address with a path stops the
run with `Set gateway.server.url in forager.yaml to an address with no path`, and so does
`qory run pool` at its start. The registry's host is never the realm, since the
instance does not start with the same host for both. A realm with another scheme, host, port or
path stops the run with:

```text
qory run: Ask Qory Apiary's instance admin to put the registry's token realm at https://apiary.example.com/registry/token
The registry's token realm is
  https://registry.example.com/registry/token,
  and the instance's token route is https://apiary.example.com/registry/token.
```

A run from a run key or a run code prints the lines after the first alone:

```text
qory run: the registry's token realm is
  https://registry.example.com/registry/token,
  and the instance's token route is https://apiary.example.com/registry/token
```

A run with no address of the instance takes no realm. Its install stops with:

```text
qory run: Set gateway.server.url in forager.yaml to the address of Qory Apiary
The pool's forager.yaml sets no gateway.server.url, so qory cannot check the registry's token realm https://apiary.example.com/registry/token.
```

A run from a run key or a run code prints the second line alone, and when that line is
longer than 100 characters with `qory run: `, it goes on after its first comma on an
indented line:

```text
qory run: the pool's forager.yaml sets no gateway.server.url,
  so qory cannot check the registry's token realm https://apiary.example.com/registry/token
```

A run that starts from a run key has no `gateway.server` section in the `forager.yaml`
it reads, so it stops there when its `pool.registry` or run code sets a registry. Any
other status stops the run at once. A registry whose cache never held the runtime
stops the run with:

```text
qory run: Check that the instance's registry reaches the publisher of claude, then run again
The registry has never held claude and could not fetch it:
  shared/runtimes/claude:newest returned 404.
```

From npm, `qory run` reads, in this order, for Claude Code:

1. `/-/package/@anthropic-ai/claude-code/dist-tags`, whose `latest`, the block's
   `install.source.dist_tag`, is the version;
2. `/@anthropic-ai/claude-code-linux-x64/<version>`, or `-linux-arm64`, `-darwin-arm64`
   or `-darwin-x64` for the other platforms, whose `dist.integrity` is the sha512
   checksum and whose `dist.tarball` is the tarball, which must be on
   `registry.npmjs.org`;
3. the tarball, when the version's folder does not exist.

For Codex, npm publishes each platform's build as a version of the same package, so
`qory run` reads `/-/package/@openai/codex/dist-tags`, then
`/@openai/codex/<version>-linux-x64`, or `-linux-arm64`, `-darwin-arm64` or
`-darwin-x64`, then its tarball, with the same checks.

#### A pinned version

A stack pins the version of a runtime with `runtimes`, in its `qory-stack.yaml` or in the
harness section of the checkout's `qory.yaml`, whose pin of a runtime wins
([the harness contract](../contracts/harness/v1/README.md#the-stack)):

```yaml
runtimes:
  codex:
    version: 0.167.2
```

With a pin of the run's runtime, `qory run` installs that version, and reads neither the
registry's `newest` nor npm's dist-tags:

- From the registry, it reads `shared/runtimes/<runtime>:<version>`, then the manifest of
  the run's platform by its digest, then the layer, with the same checks. The
  registry returns 503 while it fetches a version it does not have yet, and `qory run`
  waits for it as for `newest`.
- From npm, it reads `/@anthropic-ai/claude-code-linux-x64/<version>`, or
  `/@openai/codex/<version>-linux-x64`, or the build of the run's platform, then the
  tarball, with the same checks.

A runtime that the stack does not pin installs its newest version. When the registry
returns 404 for the version's tag, or npm returns 404 for the version's document, the
run stops before its session. A run on a person's machine prints the fix, with the name
of the file that pins the version, then the cause. When the pin comes from a base fetched
over git, the fix shows the checkout's `qory.yaml` or `harness.yaml`, because the base's
file is in a cache clone; a pin in that file wins over the base's:

```text
qory run: Set runtimes.codex.version in qory.yaml to a version the registry has.
  The registry has no codex 0.167.9.
```

A run from a run key or a run code prints the cause alone:

```text
qory run: the registry has no codex 0.167.9
```

#### npm's signature

Before it uses a version, from npm or from the registry, `qory run` checks npm's
signature of it. npm signs `<package>@<version>:<checksum>`, such as
`@openai/codex@0.170.0-linux-x64:sha512-<checksum>` or
`@anthropic-ai/claude-code-linux-arm64@2.1.320:sha512-<checksum>`, with ECDSA P-256 and
SHA-256. qory has npm's public keys built in, from
<https://registry.npmjs.org/-/npm/v1/keys>, and never fetches them. From npm, the
signatures are `dist.signatures` of the version's document: 1 to 16 entries, each with
the members `keyid`, at most 128 bytes with no control character, and `sig`, at most
1 KiB, by those exact names, once each; qory ignores other members. One signature by a
key that qory has and that has not expired must verify. Otherwise the run stops before
it reads the tarball:

- no signature, or a signature that does not verify:

  ```text
  qory run: Check the source of codex's releases.
    npm's signature of codex 0.170.0 does not verify.
    The key is SHA256:<keyid>.
  ```

- only keys that qory does not have: a newer qory has npm's new key.

  ```text
  qory run: Update qory.
    npm signed codex 0.170.0 with a key this qory does not have.
    The key is SHA256:<keyid>.
  ```

- only keys that expired: a newer version of the runtime is signed by npm's current key.
  With a pinned version, the fix is to pin a newer one:

  ```text
  qory run: Pin a newer version of codex.
    npm signed codex <version> with a key that expired on 2025-01-29.
    The key is SHA256:<keyid>.
  ```

  With no pin, the fix is to check where the release comes from, npm or the registry's
  runtime cache:

  ```text
  qory run: Check the source of codex's releases.
    npm signed codex <version> with a key that expired on 2025-01-29.
    The key is SHA256:<keyid>.
  ```

A version's folder that an earlier run installed is used only after the same check.

With no pin, `qory run` reads the registry's `newest`, or npm's `latest`, on every run,
and keeps no other record of the newest version: once either moves, the next run installs the new
version. On this path, `dist.integrity` comes from a document on the same host as the
tarball, so it too guards against corruption, not against a compromised host.

With no registry and a walled agent, qory needs npm's host in the run's policy. When
the run's proxy returns 403 or 407 to the CONNECT to `registry.npmjs.org`, `qory run`
stops with:

```text
qory run: Set up the instance's registry for this machine, or allow registry.npmjs.org in the run's policy.
The run's proxy returned 403 to the CONNECT to registry.npmjs.org:443.
```

`qory run` keeps each version in `<runtimes>/<runtime>/<version>/`. For a run that `qory run
pool` starts, `<runtimes>` is `runtimes` in the pool's folder, which every run of the pool
shares. For any other run, `<runtimes>` is `<state>/runtimes`, where `<state>` is
`$XDG_STATE_HOME/qory`, or `~/.local/state/qory` without `XDG_STATE_HOME`. The folder
contains `bin/<runtime>`, mode `0755`, and `integrity`, the checksum of the tarball it
came from. For Codex, it also contains the other files of Codex's folder in the tarball.

1. When the version's folder exists, the run uses it and reads no tarball: a later run
   on the same machine with the same newest version downloads nothing. A version's
   folder of Codex without `bin/codex-code-mode-host`, `codex-path/rg` or, in a Linux
   build, `codex-resources/bwrap`, each a file of at least 1 byte that everyone can read
   and run, stops the run with `Remove the version's folder once no run uses it, then
   run again`.
2. Otherwise qory reads the tarball into a temporary file in `<runtimes>/<runtime>/`, at
   most 1 GiB, and checks it against the checksum before it extracts anything. For
   Claude Code, it extracts only the program's entry `package/claude`, a regular file of
   at most 1 GiB, to `bin/claude` in a temporary folder; no other entry is written, and
   a link at the program's entry stops the run. For Codex, it extracts each entry of the
   platform's folder below `package/vendor/` to the same path below a temporary folder,
   and no entry outside that folder. Each entry is a folder, mode `0755`, or a regular
   file of at most 1 GiB, mode `0755` when its mode in the tarball lets anyone run it
   and `0644` otherwise; `bin/codex`, `bin/codex-code-mode-host`,
   `codex-resources/bwrap` and `codex-path/rg` are always `0755`. A link, a hard link, a
   path with a `.` or `..` segment, an entry twice, a file `integrity` at the folder's
   top, more than 10,000 entries, or no `bin/codex` stops the run with the fix line
   `Check the source of codex's releases.` A missing or empty
   `bin/codex-code-mode-host`, `codex-path/rg` or, in a Linux build,
   `codex-resources/bwrap` means that Codex moved its files, and stops the run with
   `Update qory.`, then `The tarball of codex <version> has no` and the missing file on
   the next line. The tarball may unpack to at most 4 GiB. qory then renames the
   temporary folder to the version's folder, so a folder at that path is always a
   complete install.

Every session of the run uses that one version, and the run holds the version's folder
until it ends. Each install removes, in `<runtimes>/<runtime>/`, the folders of versions
older than the version it installs that no run holds, and the temporary entries `.download-*` and
`.install-*` that no run is writing. It removes a version's folder only when the folder
has the shape of an install: `bin/<runtime>` and `integrity`, both regular files, in a real
`bin` folder. A folder with another content, such as one that a person made, stays. It
follows no link, and removes no other entry. A run takes its hold, and an install looks
for what to remove, only while it has the lock `<runtimes>/<runtime>/.lock`, so a run that
starts during an install keeps its version. Each run holds its version with a shared
lock on `<runtimes>/<runtime>/.hold-<version>`, which ends when the run ends.

A run that `qory run` killed may leave its container running without a hold. The install
lists the mounts of the engine's running containers (`docker ps`, then `docker inspect`,
through the wall's command in `forager.yaml`, else `docker`) and keeps each version's
folder that a mount is, contains or lies in. A machine with no such program has no
running container. When the program fails in another way, the install removes no
version's folder. An install of a Mac build does not list the mounts, since no container
runs that build.

Two runs that need the same version do not both read its tarball. The run that finds no
folder takes the lock `<runtimes>/<runtime>/.lock-<version>` and reads the tarball; the
other waits for that lock, as long as the limit of the steps before the agent's start
allows, and then uses the folder. The
lock `.lock` is not held during a download.

Forager checks only the version's folder, so before an install, `qory run` checks the
runtimes folder and `<runtimes>/<runtime>` too. A link at either stops the run with
`Replace <path> with a folder`. A `<runtimes>/<runtime>` that existed and a runtimes folder
that its group or others can write stop the run with `Run chmod go-w <path>, then run
again`, since they could replace a version's folder. A folder that `qory run` makes is set
to mode 0755. A runtimes folder or `<runtimes>/<runtime>` that neither root nor the user of
`qory run` owns stops the run with `Give <path> to root or to the user that runs qory`. qory checks no folder above the runtimes folder, since a shared one such as
`/tmp` is writable by others.

Once the program is installed, `qory run` prints one line, which is in the compose step's
lines too:

```text
qory run: installed claude 2.1.320
```

If the install fails, no session starts and `qory run` exits 1 with the error, whose first
line is the fix. The compose step's log ends with the error, and the step ends `failed`
with 1; the run then closes `failed` with `runtime_install_failed` and -1. When the run's
host proxy did not open, it closes with `no_session`. A run from a run key
or a run code, which Qory Apiary started, prints the cause alone, with no fix line, its
first letter in lower case. A long value in a cause, such as a URL, a checksum or a path
in a tarball, is on a separate indented line:

```text
qory run: the tarball of claude 2.1.320 does not match the checksum
  sha512-<checksum>
```

If the run's gateway returns 403 to a request of the install, the error ends with the
lines of the response body that start with `qory: `, unchanged. Other text of the body is
left out. A run from a run code shows:

```text
qory run: shared/runtimes/claude:newest returned 403; the code is used
qory: egress to registry.example:443 denied by the gateway: to reach the gateway's machine or a private network address, list the host itself, not a *. pattern, in the allow list of the node's policy, and allow it in the run's policy; the gateway reaches either only for such a host, and never a link-local or cloud metadata address
```

A tarball that does not match its sha512 checksum stops a person's run with:

```text
qory run: Check the source of claude's releases.
  The tarball of claude 2.1.320 does not match the checksum
  sha512-<checksum>.
```

A version's folder that was not installed from the tarball with the release's checksum
stops the run with:

```text
qory run: Remove the version's folder once no run uses it, then run again
<runtimes>/claude/2.1.320
  was not installed from the tarball with the checksum
  sha512-<checksum>
```

## Claude Code behind a wall

Every walled run of Claude Code, a person's run and a run given a run key, starts Claude
Code on an empty configuration folder. `CLAUDE_CONFIG_DIR` is `/tmp/qory-agent-home` in
the container, an empty folder of mode 0700 that qory makes after the commands the
repository's configuration runs, last before Claude Code starts; the run is refused when
anything is at that path then. A `CLAUDE_CONFIG_DIR` in `harness.launch.claude.env` does
not apply behind a wall: qory sets `/tmp/qory-agent-home` in its place. Without a wall, the
value in `harness.launch.claude.env` applies as before.

When `ANTHROPIC_API_KEY` is the gateway's placeholder, qory then writes
`/tmp/qory-agent-home/.claude.json` with Claude Code's approval of that placeholder and
nothing else, mode 0600, so an interactive Claude Code starts without asking you to approve
the key. With any other key, or none, qory writes no file there.

When Forager binds the run's transcript folder at `~/.claude/projects` in the container,
qory then makes `/tmp/qory-agent-home/projects` a symbolic link to it: Claude Code writes
its transcripts into that folder of the run directory, Forager sends them to Qory
Apiary, and a continuation of a run that ended `paused` resumes from them. Without the
bind, qory makes no link, and the transcripts stay in the container.

With the link, Claude Code would refuse the agent the files it saves long tool results in,
which are beside the transcripts. So qory makes the folder of this session's results before
Claude Code starts, and starts it with `--add-dir` for that folder, and with `--session-id`
and a new id unless the launch has `--resume` or `--session-id`. The agent and its subagents
read the results there. In a session that asks for no approvals, such as one that only reads
the checkout, the transcripts and the results of other sessions stay refused.

The empty folder holds no login, so keep the model key outside: see [The model
key](run.md#the-model-key). `HOME` stays the image's, and Claude Code reads nothing from
`~/.claude` or `~/.claude.json` there. Claude Code starts through qory, which removes the
image's values of the variables named `QORY_*`, `MCP_*` and `OTEL_*`, and those named with a
prefix of the descriptor of the session's runtime, its `env_prefixes`: `ANTHROPIC_*` and
`CLAUDE_*` for Claude Code. It also removes the values of the variables that descriptor
denies, its `secrets.denies`, such as `BUN_OPTIONS`, of `NODE_OPTIONS`, `NODE_PATH`,
`LD_PRELOAD`, `LD_AUDIT`, `BASH_ENV` and `ENV`, of `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`
and `ALL_PROXY` in either case, of `SSL_CERT_DIR`, and of each variable that points a
program at the authorities it trusts, those of `wall.ca_env` and `wall.ca_trust`
included: see [TLS on credential hosts](run.md#tls-on-credential-hosts). The values Forager,
the wall and the server set for the run stay, and so does a value of a variable with one
of those prefixes that is the gateway's placeholder. A machine's descriptor of the
runtime, `~/.config/qory/runtimes/<runtime>.yaml`, counts in place of Forager's. The run
also stops when the image has a folder of that descriptor's `system_config`,
`/etc/claude-code` for Claude Code, where Claude Code reads settings that apply over a
user's.

[The build of the target's image](run-target-image.md#the-build-of-the-targets-image) checks the image for the
runtime of the run's first session, by the same descriptor. It stops on an image or a
development container configuration that sets a variable with one of those prefixes or
names, except the proxy and certificate variables, and on an image with a folder of that
descriptor's `system_config`. An environment image that a later run starts from is checked
again for that run's runtime: an image a run of Claude Code built is refused for a run of
Codex when it sets a `CODEX_*` variable.

These checks guard against what the image and the repository's files leave in place, not
against a repository that acts against them: see [The run key](run-gateway.md#the-run-key).

## Codex behind a wall

Every walled Codex run starts Codex on a new home. `CODEX_HOME` is
`/var/lib/qory-codex-home` in the container, a fixed variable: a `CODEX_HOME` in
`harness.launch.codex.env` does not apply behind a wall. Without a wall, `CODEX_HOME` is
the runtime's directory of the composed home, as before.

qory makes two folders for the home in `<user cache>/qory/runs/<run id>`, the folder of the
run's copy, or, for a run with no copy, a new folder at that path:

- `codex-home`, bound writable at `/var/lib/qory-codex-home`. Codex writes its sessions,
  its temporary files and its state database there. The home is outside `/tmp`, because
  Codex 0.167.2 writes its helper programs, such as `apply_patch`, under
  `$CODEX_HOME/tmp/arg0-linux`, and writes none when the home is under the temporary
  folder. Codex 0.167.2 puts its helper folder, `$CODEX_HOME/tmp/arg0-linux/…`, first on
  the `PATH` of the processes it starts, so the agent can change which program a later
  hook or MCP server of the same run finds for a name such as `git`.
- `codex-fixed`, with the parts of the home the agent may not change: `config.toml` with
  qory's additions, `hooks.json` with no hook, an empty `.env`, an empty
  `environments.toml`, an empty `AGENTS.override.md`, the harness's `AGENTS.md`,
  `qory-harness-home`, and copies of the harness's `rules/`, `skills/` and `agents/`. qory
  binds each one read-only at its path under `/var/lib/qory-codex-home`, so a write into
  it fails, and so does a move or a removal of one of them. Whatever qory's umask, each
  folder in `codex-fixed` has mode 0755, and each file 0644, or 0755 when its owner may run
  it.

The skills in `/var/lib/qory-codex-home/skills` are a copy outside the harness home, so a
script of a skill finds no harness home in the folders above it. Such a script reads the
path in `/var/lib/qory-codex-home/qory-harness-home`: one line, the absolute path of the
harness home in the container, which is the value of `QORY_HARNESS_HOME`, and a line
break. The file is a regular file of mode 0644, bound read-only, so the agent cannot
change it or put another file at its path. When qory cannot write the file, the run
stops before Codex starts, and qory run exits with 1 and prints:

```text
qory run: Check the disk of the file in the next line, then start the run again.
  The write of the file with the path of the harness home failed: open <user cache>/qory/runs/<run id>/codex-fixed/qory-harness-home: <cause>.
```

The run stops in the same way when the path of the harness home has a line break, with
`Give --home an absolute path, with no line break in it or in the checkout folder's name.`
on line 1. The name of the checkout's folder is in the path of every home outside the
checkout, so a line break in that name stays with any `--home`: rename the folder.

Only a walled Codex run has `qory-harness-home`. A Codex run without a wall and a run of
another runtime have their skills in the harness home. A module ships no file or folder
of that name, at any depth under `files/<runtime>/`, for any runtime: the compose stops
with ``Remove `files/<runtime>/<path>` from module <name>.``, with the path up to that
name, and the next line ``The harness takes the path of its home from a file of that
name, so a module cannot ship one.``

The harness's Codex hooks are in neither folder's `config.toml` or `hooks.json`. qory writes
them, the hooks of `settings/codex/hooks.json` and then those of
`settings/codex/config.toml`, into `hooks.json` in a third folder, `codex-fixed/etc-codex`,
and binds it read-only at the folder of Codex's descriptor's `system_config`, `/etc/codex`.
A descriptor with more folders there gets one more such folder for each, `etc-codex-2` and
so on; a walled run whose descriptor lists none stops with ``Add a system_config folder,
such as /etc/codex, to ~/.config/qory/runtimes/codex.yaml.``, since only a machine's
descriptor of Codex can leave it out. Codex 0.170.0 runs a hook from `/etc/codex` as a
managed hook: it needs no stored hash, and a `hooks.state` setting with `enabled = false`
does not turn it off. Codex reads no hook of a `hooks.json` with one hook it cannot decode.
The compose checks each group and hook of each module's file and stops with ``Fix
`hooks.<event>[<group>].hooks[<hook>]` in `settings/codex/<file>` of module <name>.`` for
such a hook, numbered in that module's file. qory checks the composed files again before it
writes the hooks, and stops the run with the same line for such a hook, without the module
and numbered in the composed file. The bind hides a file or a folder that the image has at
`/etc/codex`, such as one with a `config.toml` or a `requirements.toml`, so an image that
the [build of the target's image](run-target-image.md#the-build-of-the-targets-image) did not make may have
that folder. The folder has mode 0755 and `hooks.json` mode 0644. qory writes both as your
user, so the container can show them with an owner other than root. The bind is read-only,
so a write, a rename or a replacement of `hooks.json` fails, and so does a new file in the
folder.

Over that `hooks.json`, Forager binds a read-only copy, in which its hooks follow the
harness's. Forager's record the prompt, each tool call and each subagent in `events.jsonl`.
Codex runs no hook for a failure, so Forager reads it from Codex's session file: a failed
shell command, a failed MCP call and a patch that could not be written have a
`dev.qory.runtime.tool_failed`, and the page shows **Failed**. A command with exit code 1 and
no output, such as a search that found nothing, counts as finished. For a call that it refuses
in [a limited session](#a-limited-session-on-codex), `qory` sends the refusal to the run's
record after it gives it to Codex: `events.jsonl` gets a `dev.qory.runtime.tool_denied` with
the reason, and the run's page shows the call as **Not run: denied**. These calls have a start
and no end:

- a call refused by Codex, or by a hook that does not report it;
- a call whose check by `qory` ended with no answer, or whose refusal `qory` could not send
  within 250 ms;
- a patch that does not fit its file, and an image that is not there;
- a shell command that wrote a patch with `apply_patch`;
- a command that outlived its turn.

The main agent's texts come from the output of `codex exec --json`, and each text of a
subagent from the session file. A Codex run without a wall has only the main agent's texts.

A bind does not hide a link: Docker binds the folder at the link's target, so a link from
`/etc/codex` to `/var/lib/qory-codex-home` would show the writable home there in place of qory's
folder. Forager stops such a run before Codex starts. Before it starts the agent's container, it
reads the target of each bind in the image, `/etc/codex` among them, and on a link there the run
closes as failed and qory run exits with 1. This holds for every walled Codex run, with
repositories or without. Forager prints:

```text
✗ wall docker: make "/etc/codex" a directory or file in the image, not a symbolic link: "/etc/codex" is a symbolic link in the image, which the engine follows, so the bind could resolve over another mount or over /qory
```

`config.toml` marks the checkout untrusted, at its path in the container and at
`/workspace`, so Codex reads no hook, rule or setting of the repository's `.codex`. It
marks the working folder untrusted at both paths too, with and without its links
resolved: in a submodule or a worktree, Codex
finds no git root for that folder and trusts it otherwise. Codex starts in the folder
that `-C` or `--cd` names, so each such folder in the run's Codex arguments is untrusted
too, resolved against the working folder, at both paths, with and without its links
resolved. A
walled read run gets `rules/read-access.rules`, which allows the `qory` commands a read
run uses and forbids each command of the modules' `read_denied_commands`; a run with any
other access gets none.

`config.toml` also sets `features.unified_exec_tty = false`, as the composed home's
`config.toml` does for a run without a wall. With a terminal, a shell that the agent starts
takes later commands through `write_stdin`, for which Codex 0.170.0 runs no `PreToolUse` hook,
so the harness's guard would not run for them. A call with `tty: true` fails with
``TTY execution is disabled by config; omit `tty` or set it to false.``, and an agent
cannot start an interactive shell.

`config.toml` also sets `web_search = "disabled"`, as the composed home's `config.toml` does
for a run without a wall. Without the key, Codex 0.169.0 turns web search on: cached, or live
in a run with `--sandbox danger-full-access`, which qory adds to a walled `codex exec` run. In
a walled run, qory stops `--search` and `-c web_search`, so the agent has no web search tool.

A walled Codex run copies the composed home's `skills/`, `rules/` and `agents/` with every
link replaced by the file or folder it leads to, since Codex 0.167.2 passes over a
`SKILL.md` that is a link. A link whose target lies outside the composed home, the folders
of the harness's modules and qory's module cache fails the run with ``Remove the link
`<path>` from the harness.`` and the next line ``It leads to `<target>`, outside the
harness's modules, and a Codex run copies only files inside them.``

qory removes both folders when the run ends, also when the copy stays. If qory is killed
or crashes, `<user cache>/qory/runs/<run id>` stays, with Codex's session transcript in
`codex-home/sessions`. Remove that folder yourself: qory does not remove it later. A run
with no copy whose folder `<user cache>/qory/runs/<run id>` exists stops before the agent
starts with ``remove the run's folder, or start the run again with another id`` and the
next line ``A walled Codex run writes its Codex home in a new folder, <folder>, and that
folder exists``.

## Codex arguments that stop a run

qory and Forager set the model provider, the settings and the hooks of a Codex run.
Forager puts its `--config` flags ahead of the run's Codex arguments, and Codex takes the
last flag for a key.

qory stops every Codex run, walled or not, before the agent starts, with exit status 1,
when an argument before `--` turns off the trust of the hooks, sets project trust, or
changes a hook setting:

- `--dangerously-bypass-hook-trust`, also with `=`: ``Remove
  `--dangerously-bypass-hook-trust` from the run's Codex arguments.`` and the next line
  ``A Codex run takes its hook trust from qory and Forager, not from the arguments.``
- `--trust`, also with `=`: ``Remove `--trust` from the run's Codex arguments.`` and the
  next line `` `--trust` saves trust for a project folder with no trust setting, and Codex
  then reads the folder's `.codex/config.toml`, which can set `features.hooks = false`. ``
- `--config <key>=<value>` in the forms `--config`, `--config=`, `-c`, `-c<key>=<value>`
  and `-c=<key>=<value>`, where the key is `hooks`, `features.hooks`,
  `features.codex_hooks`, `features.unified_exec_tty` or `projects`, a key under one, such
  as `hooks.Stop`, or the table `features` above them: ``Remove the `<flag>` flag and its
  value from the run's Codex arguments.``, where `<flag>` is `-c` or `--config` as typed,
  and the next line ``In this run, qory reserves `<key>`; the run takes no value for it
  from the arguments.`` For a table above a reserved key, the next line is `` `<key>` is a
  table that contains `<reserved key>`, which qory reserves in this run. ``, such as, in a
  run without a wall, `` `features` is a table that contains `features.hooks`, which qory
  reserves in this run. ``
- `--enable <feature>` or `--disable <feature>`, also with `=`, of `hooks`, `codex_hooks`
  or `unified_exec_tty`: ``Remove the `<flag>` flag and its value from the run's Codex
  arguments.``, where `<flag>` is `--enable` or `--disable` as typed, and the next line
  ``In this run, qory reserves `features.<feature>`; the run takes no value for it from
  the arguments.``

qory also stops a walled Codex run in the same way when an argument before `--` is one of
these:

- `--config <key>=<value>` in the same forms, where the key is another key that qory
  reserves in a walled run, `skills` or `cloud.skills`, a key under one, or a table above
  one, such as `cloud`, with the `--config` lines.
- `--enable <feature>` or `--disable <feature>`, also with `=`, for every feature other
  than `hooks`, `codex_hooks` and `unified_exec_tty`:
  ``Remove the `--enable` flag and its value from the run's Codex arguments.``, or the
  same with `--disable`, and the next line ``A walled Codex run takes no feature from its
  arguments, `<feature>` included.``
- `--oss` or `--local-provider`: ``Remove `<flag>` from the run's Codex arguments.`` and
  the next line ``A Codex run takes its model provider from qory and Forager, not from the
  arguments.``
- `--profile <name>`, `--profile=<name>`, `-p <name>`, `-p<name>` or `-p=<name>`: ``Remove
  `--profile` from the run's Codex arguments.`` and the next line ``A Codex run takes its
  settings from qory and Forager, not from a profile.``
- `--ignore-user-config`: ``Remove `--ignore-user-config` from the run's Codex
  arguments.`` and the next line ``A Codex run takes its settings from qory and Forager,
  not from the arguments.``
- `--search`: ``Remove `--search` from the run's Codex arguments.`` and the next line ``A
  Codex run takes its web search setting from qory and Forager, not from the arguments.``
- `--remote <addr>` or `--remote-auth-token-env <name>`, also with `=`: ``Remove
  `--remote` from the run's Codex arguments.`` and the next line ``A Codex run takes its
  app server from qory and Forager, not from the arguments.``, or the same with
  `--remote-auth-token-env`.

The key or feature is on the second line, so the first line does not grow with the key.
A key or feature has each control character written as an escape, such as `\n`.
Arguments after `--` pass unchanged.

A Codex run without a wall gets a shorter check of its other arguments, from Forager: the
run stops before Codex starts, with exit status 1, when a Codex argument before `--` is
one of these:

- `--config <key>=<value>` or `-c` in any form, where the key is a key Forager sets for
  Codex, such as `model_provider`, `web_search` or `features.apps`, or `model_providers`,
  `profile`, `profiles`, `responses_api_metadata`, `openai_base_url`, `chatgpt_base_url`,
  `experimental_realtime_*_base_url`, `skills` or `cloud.skills`, a key under one, or a
  table above one.
- `--enable` or `--disable` of `plugins`, `apps` or `connectors`.
- `--oss`, `--local-provider`, `--profile`, `-p`, `--search`, `--ignore-user-config` or
  `--remote`.

qory prints Forager's two lines: the fix, which contains the flag, then the cause. For
`-c model_provider=x` they are:

```
✗ remove the -c that sets model_provider from the launch's arguments
  the session sets that setting for Codex, or the setting changes where Codex sends its requests
```

For `--config <key>=<value>` and `--config=<key>=<value>` with a key Forager sets, they
are:

```
✗ remove the --config pair that sets <key> from the launch's arguments
  the session sets <key>, and a later pair overrides the session's value
```

Every other argument of a run without a wall passes unchanged.

## A limited session on Codex

A review session and the session that writes the locked checks have limits on what they run,
read and write. On Codex, a `PreToolUse` hook of qory's, in `/etc/codex/requirements.toml`,
asks `qory` in the wall about each call before it runs. The model gets the reason of a refusal
and can go on.

- **Commands.** The session runs only the commands that its workflow needs: for a review, the
  checks script and `/qory/qory run verdict`, `work-item show` and `artifact pull`; for the
  locked checks, those of [the session that writes the locked
  checks](run-checks.md#the-session-that-writes-the-locked-checks). Both also run
  `find . -mindepth 3 -maxdepth 3 -path './.qory/repositories/*' -type d`, in this form alone.
  A command with a redirect, a variable, a substitution or a comment is refused, and so is
  each command after `;`, `&&`, `|` or a new line that is none of them. Characters in single
  quotes are text.
- **Reading.** Codex reads files through its shell, so the session gets the server
  `qory_review`, with the tools `read_file`, `list_directory` and `search_in_files`. It reads
  the folders of the session, `/tmp/qory-artifacts` and the harness's skills, by absolute
  path. In a review, these are the folders and files of the `Read` rules in [A review session in
  a run that writes](run-reviews.md#a-review-session-in-a-run-that-writes). It leaves out the files that
  `modules/core/skills/run-artifacts/secret-files.txt` of the harness lists. `read_file` returns
  at most 24 KB. The last line of a read that is cut has the arguments that read on, also inside
  a long line. `view_image` shows images of the same folders.
- **Writing.** `apply_patch` writes only in the reports folder of a review, and in the checkout
  and the artifact folders of the session that writes the locked checks. It writes no file of a
  `.git` folder.
- **Agents.** The harness's reviewers have no shell, write only
  `<reports folder>/<agent>.json`, and start no agent. Another agent has the limits of the
  session.
- **Any other tool** is refused, except those that read the time or ask a person.

A call is refused, not run, when the hook fails, is killed or runs out of time. A `PreToolUse`
hook of the harness still runs and can refuse a call. One that changes a call refuses it, since
qory checked the call as the model made it, and one that runs no command stops the run.

**Use Codex 0.180.0 or later.** Before the session starts, `qory` tests the limits on the Codex
that is installed, which takes up to two seconds. Codex runs in the session's container and
working folder, with its files, flags and model, but with no key, no hook or server of the
harness, and a stand-in for the model inside `qory`. The stand-in makes Codex try what the
limits are about: a shell command, a patch, the start of an agent, a call whose hook is killed,
text for a running shell, a script that opens a file or a connection, and each other tool that
Codex has. One agent does start, and tries a shell command and a patch. `events.jsonl` has none
of these calls. The session starts only when `qory` was asked about each call and no refused
one had an effect. Otherwise, and when the test does not finish within 60 seconds, the error
names the cause:

```
Pin a version of codex that qory can limit, or update qory.
codex 0.191.0 ran a shell command that qory had refused, so the session does not start.
```

When Codex breaks the test off with an error, such as one about a key of `config.toml`, that
error is the last line:

```
Fix the error of codex, or pin a version that qory can limit.
codex 0.191.0 did not finish qory's test of the limits, so the session does not start:
Error loading config.toml: /var/lib/qory-codex-home/config.toml:3:1: unknown configuration field `modle`
```

A tool whose call does not reach `qory` stops the start too:

```
codex 0.191.0 has a new tool that qory cannot test: new_tool, so the session does not start.
```
