# The build of the target's image

A run whose documents have `build` builds its target's image first, and then works in
that image. The build runs once per run, before session 1. Later sessions and reviews use
the built image.

1. The run opens in the image that `wall.prebuild_image` names: an entry of
   `wall.images` with `docker: true` and a runtime such as `sysbox-runc`. `wall.image`
   stays the run's default image, and the push checks run in it. The machine also needs
   `wall.user`, `wall.images_allow` covering `build.image_destination`, and, when
   `pool.registry` is set, both places of `build` under it. A run with no wall stops
   with `set wall.adapter to docker in forager.yaml, with no --wall none: a run that
   builds its target's image runs behind a wall; the code is used`, and one whose
   `wall.images_allow` does not cover the place with `add <image_destination> to
   wall.images_allow in forager.yaml: a run that builds its target's image starts in the
   image it pushes there; the code is used`. Both close the run `failed` with
   `machine_setup_invalid` before any container starts.
2. The run stops before the build when its policy selects another image, with `ask Qory
   Apiary's instance admin: the run's policy selects the image <image>, and a run that
   builds its target's image starts in wall.prebuild_image; the code is used` and the
   reason `machine_setup_invalid`. It also stops when its policy is not the one of the
   server's run configuration, with `build: set a run configuration for the run's
   workspace in Qory Apiary: the build runs under its policy alone, and the run's policy
   is <source>; the code is used` and the reason `machine_setup_invalid`.
3. The fetch step fetches the head of the target's default branch, after the run's
   repositories, into a separate folder: `pool/runs/<run id>` in qory's state
   directory, outside the working folder. The step's log says `fetching <repository> at
   its default branch's head to build the environment image` first. A run that fetches
   none of its repositories still has the fetch step, for this fetch alone.

   qory then reads the environment_ref of the fetched commit: the git object id of the
   folder `.devcontainer`, or, when `.devcontainer` is not a folder, of the file
   `.devcontainer.json`. When it is not `build.environment_ref`, someone changed the
   configuration after Qory Apiary read it, and the step's log says `no action needed:
   the target's development container configuration changed after Qory Apiary read it,
   so this build shares no environment image with other builds`. The build then makes
   the target image from the fetched commit alone: it pushes nothing to
   `build.environment_destination` and does not start from `build.environment_image`.
   `dev.qory.run.built` then has no environment image, and such a run never ends with
   `environment_image_missing`. The build prints neither `build: kept the environment
   image as …` nor `build: kept no separate environment image, …`.

   The build also shares no environment image when the image is built from a file
   outside the folder or file that the environment_ref is the id of. For the folder
   `.devcontainer`, `devcontainer.json`, the Dockerfile, the build context and every
   local feature must be in `.devcontainer/`. For the file `.devcontainer.json`, the
   configuration must use `image`, with no Dockerfile and no local feature. The step's
   log then says `keep devcontainer.json, its Dockerfile, build context and local
   features in .devcontainer/ to share the environment image with other builds: this
   build reads files outside .devcontainer/, so it shares none`, and the build goes on
   as above.

   The files on disk after the checkout must also be that folder or file byte for byte. A
   `.gitattributes` rule that changes their line ends or encoding, a submodule or an empty
   folder in `.devcontainer`, a link in it that is absolute, that does not resolve, or
   that leaves it at any step as the system follows it, even to come back (a link may pass
   through the repository's root and back in, as `../.devcontainer/x` does), and two names
   that differ only in case on a disk that ignores case, as on macOS, each stop the
   sharing. The step's log then says `remove the .gitattributes rules, submodules and
   outward links that change .devcontainer/ or .devcontainer.json on checkout to share the
   environment image with other builds: the checked-out files differ from the commit, so
   this build shares none`, and the build goes on as above.

   When `build.environment_ref` is not a git object id, the target is not a git
   repository qory can check, so the build shares no environment image, with no line.

   When git cannot read the environment_ref of the fetched commit, the run closes
   `failed` with `target_fetch_failed` and `The read of the environment definition in the
   fetched repository failed: git ls-tree: <cause>; the code is used`.
4. After the compose, Forager's `build join` step runs `qory run prebuild-step` behind
   the wall, in that folder. The build gets none of the run's variables: none of the
   server's, of `--env` or of `wall.env`. It gets the proxy, without its password, and
   `QORY_RUN_ID`.
5. qory checks the build's result, writes `dev.qory.run.built`, and switches the run to
   the built image, `<build.image_destination>@<digest>`. While the gateway does not
   answer, or answers that it may take the switch later, such as with 503, qory sends the
   same image again, waiting longer each time, for up to 2 minutes. A switch still refused
   ends the run `failed` with `build_platform_failed` and `The run built its image, and
   could not start in that image; the code is used`. When a container of the run may still
   run after the failed switch, the line is `The run built its image, and could not start
   in that image. A container of the run may still run; the code is used`. Ask the
   instance admin to remove that container. A switch to an image outside
   `wall.images_allow` ends it with `machine_setup_invalid` and the line of step 1.
6. The run then goes on as any run, in the built image: the image's fetch, the hooks, the
   setup and the sessions.

**What the instance admin installs.** A machine that runs builds needs:

- Linux, with Docker Engine 28 or later and a runtime for nested Docker, as [Nested
  Docker](run.md#nested-docker) describes;
- Qory's `prebuild` image, or an image built FROM it, as [Qory's images](run.md#qorys-images)
  shows, defined in `wall.images` and set in `wall.prebuild_image` as step 1 describes;
- a CA bundle at `/etc/ssl/certs/ca-certificates.crt`, or at another path that [TLS on
  credential hosts](run.md#tls-on-credential-hosts) lists, when the run has an authority made
  for it.

The fetch for the build runs on the machine through the run's host proxy, which does not
start without that CA bundle. The run then closes `failed` with `target_fetch_failed` and
stops with `The run's host proxy, through which qory fetches the run's repositories, did not
open: install a CA bundle at …`.

The fetch for the build may take 15 minutes and the build 30 minutes. Neither counts in
the 30 minutes of the steps before the agent's start. The build's session, with the push
of its images, may take 40 minutes. Past its limit, the run ends `cancelled` with the
reason `timeout` and exits 124, with `the run was cancelled during the fetch of the
target's default branch for the build:` or `the run was cancelled during the build of
the environment image:`, then the limit it ran past: `the fetch for the build may take
at most 15 minutes; the code is used`, `the build may take at most 30 minutes; the code
is used`, or, for the build's session, `the build and its push may take at most 40
minutes; the code is used`.

A build that fails ends the run `failed`, with its line and a reason that says which
side failed: the repository's configuration, or Qory.

| Reason | Side | When |
|---|---|---|
| `build_config_missing` | repository | The target has no development container configuration at its default branch's head, such as no `.devcontainer/devcontainer.json`. |
| `build_config_refused` | repository | The configuration asks for what the build does not take, such as `dockerComposeFile`, neither `image` nor `build`, features that ask for access to the host, a `RUN` keyword split over two lines, or a `build.cacheFrom` entry that starts with `-`. |
| `build_commands_failed` | repository | What the configuration runs failed: a `RUN` step of its Dockerfile or features, `onCreateCommand` or `updateContentCommand`, a `COPY` of a file the repository does not have, or a pull of a base image or feature it names that its registry does not have or denies. |
| `prebuilt_image_too_large` | repository | The image is larger than the run allows. |
| `build_platform_failed` | Qory | Qory's side of the build failed, such as the push of the images, the gateway refusing or not answering the build join or the switch, a `wall.prebuild_image` without buildx, a pull that did not reach its registry, was rate limited or failed on TLS, or a denied pull of a standard image, `<pool.registry>/shared/<name>`. A failure qory cannot place gets this reason too. |
| `environment_image_missing` | Qory | The environment image is not in its registry. A pull of it that fails for another reason, or a refusal of it, is `build_platform_failed`. |

The build writes its cause to its result. qory takes only the causes it knows from the
result, which is written where the repository's code runs, and ends any other with
`build_platform_failed`. It takes `environment_image_missing` only for a run with
`build.environment_image`, and `prebuilt_image_too_large` only for a run with
`build.largest_prebuilt_image_bytes`; otherwise those also end with
`build_platform_failed`.

When the build of the images, its start, or the read of its result fails, the line
starts with `build: `. A failed push of the images, or a
failed read of their digests or size from the registry, prints its line with no `build: `,
such as `check docker push's lines behind the wall, and that the run's egress reaches the
registry: docker push exited 1`. When the build wrote no error to its result, the
line after it, `the build's last line: <line>`, quotes the last line the build wrote.
qory reads the result only when it is a regular file of at most 1 MiB. A build join
the gateway returned an error for ends the run `failed` with `build_platform_failed`
and `build: The gateway returned an error for the start of the build: <error>`; one that
got no response, with `build: The start of the build got no response from the gateway, so
qory cannot tell whether the build ran`; one whose gateway did not prove the key that the
run key names, with `build: ask Qory Apiary's instance admin to check the run's gateway:
<cause>, so qory cannot tell whether the build ran`. A run stopped during the fetch or the
build ends as any run stopped before its session. A run that Qory Apiary closes during the
build, or ends before the build join or the switch, ends as one it closes during a
session, with Qory Apiary's reason and `and the build was stopped`. The build's lines go
to stderr and the step's log as the build wrote them, with no `qory run: ` before them,
and never to the status descriptor.

The build fetches the target's repository from the host of the run's repositories,
`QORY_RUN_SYSTEM`. A fetch for the build that fails ends the run `failed` with
`target_fetch_failed` and the fetch's line. When the target has no address on that host,
the fetch step stops the run before the build. The run closes `failed` with
`build_platform_failed`, and qory exits 1 with these lines, then `qory run: the record is
in <record>`:

```text
qory run: build: The run's target is not a repository, so the build did not start
  The target has no address on <host>, the host of the run's repositories, and the build builds a repository.
```

With no `QORY_RUN_SYSTEM`, line 2 is `The run has no host for its repositories, and the
build builds a repository.`, indented by two spaces as well.

**The build's two steps.** `qory run prebuild-step` builds the development container
configuration of the fetched repository on the wall's nested Docker, in two steps:

1. The environment step builds the environment image from the configuration. The build
   keeps this image apart, tagged `<build.environment_destination>:<run id>`, and
   pushes it, only when the image depends on the configuration alone: no
   Dockerfile, build context or local feature outside `.devcontainer/`, and no
   `${localEnv:…}`, `${env:…}`, `${localWorkspaceFolder…}` or `${devcontainerId}` in
   `image`, `build` or `features`. Otherwise it prints `build: kept no separate
   environment image, since <reason>; the target image contains the whole build`, but
   not when the fetch step found that the build shares no environment image, as step 3
   of [The build of the target's image](#the-build-of-the-targets-image) says. When
   the documents set `build.environment_image`, the build skips this step and pulls that
   image, with `build: pulled the environment image <image> in <seconds>s; the
   environment step is skipped`.
2. The target step builds the target image from the environment image, tagged
   `<build.image_destination>:<run id>`. It adds the Docker engine, Chromium, ffmpeg and
   the parsers, as **The tools step** in this section describes, and makes the wall
   user, `wall.user` in `forager.yaml`, the image's user. Then it copies the repository to `/workspace` and
   runs the configuration's commands there, as the wall user.

The `docker build` steps get the run's proxy as Docker's predefined build arguments,
`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `ALL_PROXY` and `FTP_PROXY`, which the image does
not keep. The configuration's commands get the proxy, and the run's authorities as
`ca.pem` when the run has them, from a folder bound read-only at `/qory/proxy`, never from
the container's environment. So `ssh`, `git://`, anything over UDP, and a pull from a
registry outside the run's egress fail in the build. The same folder gives the commands
the variables the harness's modules export, as a session gets them, such as a package
manager's store; the proxy's and the configuration's values win.

**The run's certificates in each step.** Behind the wall, the run's proxy ends TLS for
each host that the run holds a credential for, such as the host of the run's
repositories, with a certificate of the run's authority. So each `RUN` step of the build
gets the run's bundle of authorities, for that step only:

- The bundle is a secret mount at `/run/qory/ca.pem`, which every user of the step can
  read, and `SSL_CERT_FILE`, `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`,
  `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `AWS_CA_BUNDLE` and the variables that
  `wall.ca_env` and `wall.ca_trust` list are set to that path. curl, git, Node, Python's
  `requests` and the other programs that read these variables trust the run's
  certificates.
- Every `RUN` of the Dockerfile gets them, in every stage, `ONBUILD RUN` included, and so
  do the features' install scripts and the tools step. qory runs `devcontainer build`
  with a `docker` program that qory provides, which adds the mounts to a copy of the
  Dockerfile that `devcontainer build` writes, in a folder of the build, and removes the
  copy after the build. The repository's files do not change. The `ONBUILD` triggers
  that come with a base image, from the build that made it, run without the mounts.
- The bundle contains the authorities of the base image, then the run's. The base image
  is the image of `image`, or the image that the Dockerfile's `build.target` stage
  starts from, or its last stage when `build.target` is not set. So a step trusts what
  the base image trusts, as it does without the wall, and the hosts that the proxy
  answers for. qory reads the base image's authorities from the first of
  `/etc/ssl/certs/ca-certificates.crt`, `/etc/pki/tls/certs/ca-bundle.crt`,
  `/etc/ssl/ca-bundle.pem` and `/etc/ssl/cert.pem` that has one, as the wall does for the
  agent's container.
- Every stage gets the same bundle. A stage that starts from another image trusts the
  base image's authorities, not that image's: a fetch from a host whose certificate only
  that image trusts fails.
- When the base image is not known before the build, such as `FROM scratch` or a name
  with a build argument, or it has no authority at those paths, the bundle is the run's
  bundle: the `prebuild` image's authorities and the run's. A base image that the engine
  does not have before the build, such as one pinned by digest, qory pulls first, as the
  build pulls it, and shows `build: pulled the base image <image> in <seconds>`. When
  that pull fails, or qory cannot read the base image, the bundle is the run's bundle
  too, and the build's log shows `build: RUN steps trust the run's bundle, not the
  authorities of <image>, which qory could not read: <reason>`, where the reason is the
  last line of the failed `docker` command.
- BuildKit takes a secret of at most 500 KiB. When the base image's authorities and the
  run's are larger, the bundle is the run's bundle, and the reason in that line is `its
  authorities and the run's are larger than 500 KiB, the most a build secret can be`.
- An authority that a `RUN` step or a feature adds to the image is not in the bundle, so
  a later step that sets one of the five variables does not trust it.
- Nothing stays in the image: a secret mount is in no layer, and the variables are in
  neither the image's environment nor its history. An image may set the five variables
  to files in the image. The build stops on an image whose environment sets one of them
  to a path under `/run/qory/`, which an `ENV` line that reads the `ARG` lines below
  writes, with `build: remove the ENV lines that set <names> to a path under /run/qory/:
  that folder exists only during a RUN step; the image is removed`.
- Programs that read only the system's store of certificates, or a separate store, do
  not trust the run's certificates: `apt-get` over `https`, Debian's `wget`, which uses
  GnuTLS, and Java's `cacerts`, with Maven and Gradle. Nor do commands that clear the
  environment, such as `env -i`, `su -` and `sudo` with its default `env_reset`. On a
  host that the proxy ends TLS for, these fail with a certificate error.
- The mounts change each `RUN` step's cache key once: a cache of a build without them,
  such as one that `build.cacheFrom` names, does not match, and the next build's cache
  does. The bundle's content is not in the key.

A Dockerfile that pins its frontend with a syntax line, such as `# syntax=docker/dockerfile:1.4`,
or with `build.args.BUILDKIT_SYNTAX`, needs a `docker/dockerfile` with secret mounts,
which BuildKit added in 1.2. Before 1.10, where BuildKit added `env=` on a secret mount,
the frontend cannot set a variable from a secret, so each stage
gets the five variables as `ARG` lines set to `/run/qory/ca.pem`: `docker history`
shows that path, never the bundle. Before 1.2, the build stops before it builds, with
`build: raise the syntax line of .devcontainer/Dockerfile to docker/dockerfile:1 or later:
the build gives each RUN step the run's certificates through a secret mount, which
docker/dockerfile:1.1 does not have`, or, for the build argument, `build: raise
build.args.BUILDKIT_SYNTAX in .devcontainer/devcontainer.json to docker/dockerfile:1 or
later: …`. A Dockerfile with no syntax line builds with the frontend of the wall's Docker
Engine.

When qory cannot give each `RUN` step the mounts, the build stops before any step runs,
with one of these lines:

- `build: keep RUN keywords on one line and heredocs as <<NAME: qory could not mount the
  run's certificates`, when a `RUN` keyword is split across a continued line, such as
  `RU\` then `N` on the next line, or a here-document ends with a word other than
  letters, digits, `_`, `.` and `-`, such as `<<EOF;` or `<<-` with no word, since qory
  cannot then tell which lines are instructions.
- `build: install Docker's buildx plugin in the prebuild image: qory gives certificates
  only to buildx builds`, when `devcontainer build` runs another build, such as `docker
  build` when the `prebuild` image has no buildx plugin.
- `build: check that qory and devcontainer build share TMPDIR: buildx did not get one
  Dockerfile under it`, when `docker buildx build` gets no Dockerfile, more than one, a
  file that is not in the folder `TMPDIR` names, or `/tmp` when it is not set, or an
  option without its value.
- `build: check the folder TMPDIR is set to: qory could not read the Dockerfile
  devcontainer build wrote: <reason>`, such as `it is larger than 16 MiB`.
- `build: check the build's temporary folder: qory could not write the Dockerfile with
  the run's certificates: <reason>`.

A `build.cacheFrom` entry, or a field of one, that starts with `-` stops every build,
with or without the wall, since `docker buildx build` can read it as an option:
`build: start each build.cacheFrom entry with an image or type=registry, not with -, in
.devcontainer/devcontainer.json`.

A build without the run's bundle, `/qory/ca-bundle.pem`, adds no mount.

The build pulls each image and each feature of the development container configuration
from its registry: Docker Hub for a name with no host, such as `debian:12`. Add the hosts
of each of those registries to each allow list that is under `enforce`: the
`security_policy` of the workspace's run configuration in Qory Apiary, and
`gateway.egress.allow` in the gateway's `forager.yaml` (see [A run's policy
file](run-server.md#a-runs-policy-file)). A pull from these registries needs these hosts:

- Docker Hub: `registry-1.docker.io`, `auth.docker.io` and
  `production.cloudfront.docker.com`;
- GitHub's registry, which serves the features under `ghcr.io/devcontainers/features`:
  `ghcr.io` and `pkg-containers.githubusercontent.com`;
- Microsoft's registry: `mcr.microsoft.com` and `*.data.mcr.microsoft.com`;
- Quay: `quay.io` and `*.quay.io`.

Allowing a registry's hosts lets every run of the workspace reach that registry and upload
to it, the agent's sessions of the run that builds included. Docker Hub, GitHub's registry
and Quay accept uploads from anyone with an account. So allow only the registries that
your builds read from.

The helper then pushes the environment image, when the build kept one apart, then the
target image, with `docker push` through the run's proxy and a docker configuration that
has no login. It writes what it pushed, or why it did not, to `out/result.json`. From the
result, qory writes `dev.qory.run.built` with the target image by digest, its size in the
registry, the commit the build fetched, and `build.environment_ref`. The event has the
environment image by digest when the build pushed one or started from
`build.environment_image`. It has the configuration's base image by digest when the build
resolved it, and none when the build started from `build.environment_image`, or when the
Dockerfile starts `FROM scratch` or from an image whose name or platform is known only
during the build. The build's last line is `build: built <image> in <seconds>s: <size>`,
with the size such as `4.1 GiB (4400000000 bytes)`.

**The tools step.** The target step adds tools to the image it starts from, whether
the configuration builds that image or names a prebuilt one, such as
`mcr.microsoft.com/devcontainers/base`. The run's sessions find them without a download.

Before it adds them, the step upgrades the packages of that image from the package sources
that the image has. It removes no package, and keeps the version of each package that the
image holds or pins, and each configuration file that was changed. A source that the build
cannot reach, or whose signature is not valid, is skipped; on Alpine 3.17, it stops the
build. When no source is left, the build stops, and its log has `Check that the build can
reach the package sources of the base image.`

The step adds:

- The Docker engine, so a session under the nested Docker daemon that Forager starts can
  run `docker compose up`: `dockerd`, `containerd`, `containerd-shim-runc-v2`, `runc`,
  `docker-init`, `docker-proxy` and `docker` in `/usr/local/bin`, from Docker's static
  release 29.10.2 from `https://download.docker.com/linux/static/stable/`, and the Compose
  plugin 5.8.1 from the `docker/compose` release on GitHub at
  `/usr/local/lib/docker/cli-plugins/docker-compose`. The step checks the sha256 sum of
  each download, which is in `internal/prebuild/tools.go` and equals the one in
  `images/agent-docker/Dockerfile`, before it installs the file. The base image's package
  manager installs `iptables`, which brings `ip6tables`, with the base image's libraries.
  The step adds no `docker` group and no `/etc/docker/daemon.json`.
- Chromium at `/usr/bin/chromium`, and `ffmpeg` with `ffprobe`, with Noto's fonts for
  Latin and other scripts, CJK, and color emoji. Where Chromium comes from depends on the
  base image:
  - **Debian**, any release: `apt-get` installs the `chromium` package.
  - **Ubuntu 22.04 and 24.04**, `amd64` and `arm64`: Ubuntu's `chromium` package is a
    snap, which does not run in a container, so the step downloads Chrome for Testing
    161.0.8219.4, the Chromium of Playwright 1.66.1 (browser revision 1260), from
    `https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/`. `curl`
    allows `https` only and follows no redirect. The step checks the archive's sha256
    sum, which is in `internal/prebuild/tools.go`, before it extracts the archive to
    `/opt/qory/chromium`, owned by root, and links `/usr/bin/chromium` to it. It installs
    the libraries that Playwright's `install-deps` lists for the release, `curl`, and
    `unzip` with `apt-get`. A base that has a file at `/usr/bin/chromium` stops the step,
    and the build's log has `Remove /usr/bin/chromium from the base image: the build links
    it to Chromium in /opt/qory/chromium`.
  - **Alpine**, any release, `x86_64` and `aarch64`: `apk` installs the `chromium`
    package.

  `apt-get` installs `ffmpeg`, the fonts and the libraries with no recommended packages
  from the apt sources that the base image has, and removes its archives and lists in the
  same layer; `apk` installs them from the base image's apk repositories and does the same.
  Their versions are the ones the base image's suite serves on the day of the
  build, so they differ between builds.
- The Node parsers and the grammars in `/opt/qory/parsers`, as in the `agent` image (see
  [Qory's images](run.md#qorys-images)): a copy of the folder of the same path in the `prebuild`
  image.
  The folder belongs to root and is read-only for every other user.
- `node`, when the base image has none on its `PATH`: on Debian and Ubuntu, a copy of the
  `prebuild` image's `/usr/local/bin/node`, Node 24; on Alpine, the `nodejs` package,
  linked at `/usr/local/bin/node`. An image that has `node` keeps it, and gets
  `/usr/local/bin/node` as a link to it when nothing is there. The parsers need Node 20.19
  or later. When the `nodejs` package is older, the build's log has `use a base image
  whose nodejs package is node 20.19 or later: it installs node <version>`.

Then the step checks, as the wall user, that Chromium starts, `ffmpeg`, `ffprobe` and
`node` run, `dockerd --version`, `docker --version` and `docker compose version` (with
`DOCKER_CONFIG` unset) run, each parser loads at the version of `package.json`, each
grammar loads and parses a comment, and the wall user cannot write to
`/opt/qory/parsers`. The build's log prints the versions of Chromium, ffmpeg, ffprobe,
dockerd, docker, Compose, node and each parser, and the names of the grammars. A failed
check prints its fix first in the build's log, and the run stops with `build: read the
build log for the failed step, adding Docker, Chromium, ffmpeg and the parsers`, then the
last line that `docker build` wrote to stderr. Behind the wall, `apt-get` or `apk`
reaches the base image's package sources, and `curl` reaches `download.docker.com`,
`github.com` and `release-assets.githubusercontent.com`, where the Compose release
redirects, and, on Ubuntu, `storage.googleapis.com`, through the run's proxy, so the
run's egress must include them.
`storage.googleapis.com` is the one host of the Chromium download.

Before it builds a layer, the step reads `ID` and `VERSION_ID` of `/etc/os-release`, the
architecture, and whether `apt-get`, `apk` and `node` are on the `PATH`, in a container of
the base image with no network. It stops when the base is not Debian, Ubuntu 22.04 or
24.04 for `amd64` or `arm64`, or Alpine, or lacks its package manager, `apt-get` or `apk`.
The line after `build: ` is the fix, and the next line has the image's value in quotes, at
most 32 characters of it, or `empty`:

- `use Debian, Ubuntu 22.04, Ubuntu 24.04 or Alpine: the build adds Chromium only to
  these`, then `this image's ID is "<ID>"`, or `this image's VERSION_ID is
  "<VERSION_ID>"` for an Ubuntu release that is not listed;
- `use Ubuntu 24.04 for amd64 or arm64: the build adds Chromium only for these`, then
  `this image's architecture is "<architecture>"`, and the same for Ubuntu 22.04;
- `use Debian with apt-get: the build installs ffmpeg and fonts with it`, with no next
  line, and the same for each base with its package manager, such as `use Alpine with
  apk`;
- `use a base image with sh and /etc/os-release: the build could not read its system`,
  then the last line that the container wrote to stderr, when the container fails.

A Fedora base, or an Ubuntu base of another release, stops the build this way. A
`prebuild` image that is not built FROM the `agent` image stops the build with `build the
image of wall.prebuild_image FROM Qory's agent image, which has the parsers`, then `the
folder /opt/qory/parsers has none`. When neither the base image nor the `prebuild` image
has `node`, the build stops with `use a base image with node, or build the image of
wall.prebuild_image FROM Qory's agent image`, then `there is no node program at
/usr/local/bin/node`.

The step adds about 1.6 GiB to the image, measured on
`mcr.microsoft.com/devcontainers/base` for arm64 (1.3 GiB before, 3.0 GiB after), and
about 1.4 GiB on `mcr.microsoft.com/devcontainers/typescript-node` (2.7 GiB before, 4.1
GiB after). Those sizes are from before the step added the Docker engine, whose size is not
measured, and upgraded the image's packages. The upgrade added 0.4 to 0.6 GB to Debian and
Ubuntu images that were 6 to 14 months old, and 9 MB to an Alpine image.

**The size limit.** The build keeps an image of any size, unless the documents' `build`
has `largest_prebuilt_image_bytes`: an integer of 1 or more, in decimal bytes, as Docker
shows sizes (10 GB is `10000000000`). With the member, the build reads the size of the
repository's image with `docker image inspect`. The repository's image is the image of
the environment step, or the image of `build.environment_image`, before the tools step:
the limit does not count what qory adds. On
`mcr.microsoft.com/devcontainers/typescript-node`, a repository image of 2.7 GiB (2.9 GB)
is under a limit of `3000000000`, and is kept although the final image is 4.1 GiB.

When the size is greater than the limit, the build stops before the tools step, and
pushes nothing. It removes an image it built, and leaves the image of
`build.environment_image`. The run closes `failed` with the reason
`prebuilt_image_too_large`, and qory exits 1 with these lines:

```text
qory run: build: The repository's image is over the limit for an environment image.
  The image is 5.0 GB (5000000001 bytes), before qory adds Docker, Chromium, ffmpeg and the parsers.
  The limit is 5.0 GB (5000000000 bytes). The image is removed.
```

The last line has no `The image is removed.` when the build started from
`build.environment_image`. A repository image of exactly the limit is kept. Documents
that set the member to anything but an integer from 1 to 9223372036854775807, `null`
included, stop the run with `it breaks documents.schema.json`: see [What the run takes
from the response](run-code.md#what-the-run-takes-from-the-response).
