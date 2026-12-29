# Contributing

Thank you for considering a contribution.

## Where contributions go

Everywhere. Three kinds are the most useful:

- **Support for another runtime.** A runtime is one package under `internal/render/` that
  implements the `Runtime` interface: which links the checkout needs, what to write into
  its directory, which kinds it has no place for. Every existing runtime is under a
  hundred lines. Add a row to the runtimes table in `contracts/harness/v1/README.md` and a
  line in the runtime test. A runtime that changes what it reads is a fix to its package.
- **The contract.** The harness compose format under `contracts/harness/v1/`, its schemas
  and its fixtures. A module follows the contract and lives in your repository; nothing
  in this one has to change for it.
- **The `qory` command** and the compose rules.

## Contributor Licence Agreement

Copyright in this project is held by a single owner: **8wonders GmbH, and its successors and
assigns**. To keep that true, every contribution is made under the Contributor Licence
Agreement in [CLA.md](CLA.md): a perpetual, worldwide, irrevocable licence to the
contribution, including the right to relicense it, and a patent grant on the same terms as
the Apache License, Version 2.0. You keep your copyright.

Opening a pull request against this repository is your acceptance of the agreement, for that
contribution and every later one. The pull request is the record of your acceptance. Read
[CLA.md](CLA.md) before your first pull request.

The agreement names the owner with successors-and-assigns wording, so that if the
project moves into a dedicated entity, existing grants travel with it and nobody signs again.

Why a CLA at all: the licensing decisions of the project are only executable with a sole
copyright holder. Declaring it before a community exists is what makes it a kept promise
rather than a takeback.

## Licence

By contributing, you agree that your contribution is licensed under the Apache License,
Version 2.0 (see [LICENSE](LICENSE)) in addition to the CLA grant above.

## Development

The toolchain is pinned in `mise.toml`; `mise install` provides it. Go 1.27.4 and, for a
release, goreleaser.

```sh
go build -o qory .                 # the binary
go test -timeout 30m ./...         # every fixture under contracts/harness/v1/fixtures, and the unit tests
go test -timeout 30m ./... -cover  # per-package statement coverage
gofmt -l .                         # must print nothing
go vet ./...
go run github.com/mgechev/revive@v1.16.0 -config revive.toml ./...
```

Most tests that start containers skip unless `QORY_TEST_DOCKER=1` is set and the `docker`
command is on the `PATH`. `TestRunBehindARealWall` needs `QORY_WALL_HELPER` instead, the
path of a Linux build of qory. The Docker tests job in `.github/workflows/ci.yml` runs
these tests on each pull request, by the names in `DOCKER_TESTS` at the top of that file.
When you add such a test, skip it with the text `QORY_TEST_DOCKER=1 runs it` and add its
name there. To run one on your machine:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" go build -o /tmp/qory-linux .
QORY_TEST_DOCKER=1 QORY_WALL_HELPER=/tmp/qory-linux go test -count=1 -v ./cmd -run '^TestRunBehindARealWall$'
```

Some tests also need an image, another variable or the `devcontainer` command, and print
what is missing when they skip; the job's steps make each of them. On Linux, run the tests
as uid 1000, the wall's user that they set: under another uid, most real-wall tests fail
with `Permission denied`.

A change to the compose format starts with a fixture. Each fixture directory contains a
`qory-stack.yaml`, its modules under `modules/`, and under `expected/` either `error.txt`
(the exact error text) or `entries.txt` (one `kind/name module` line per composed entry).
Beside `entries.txt`, `expected/` may contain these files, which
`internal/compose/fixtures_test.go` compares:

- `AGENTS.md`: the merged instructions
- `settings/<runtime>/<file>.json`: a merged settings file, a TOML target as
  `<file>.toml.json`
- `references.txt`: the entries that reference others
- `bind.txt`: each role, with the entry that fills it
- `egress.txt`: each declared host, with the modules that declare it
- `env.txt`: each variable a module exports, with its module and value
- `push-checks.txt`: each push check, with its module, command and the types it reads
- `submit-program.txt`: the submit program's module and command
- `scope-checks.txt`: each scope check's command, with its module
- `plans.txt`: each workflow that sets a plan type
- `before-session.txt`: each workflow that declares `before_session`
- `docker.txt`: each workflow that sets `docker: true`
- `hooks.txt`: each workflow hook
- `access.txt`: the access level of each workflow
- `review-groups.txt`: each workflow that sets `review_group`
- `reviewers.txt`: each workflow that sets `reviewers`, with the agents
- `runtimes.txt`: the version each runtime is pinned to

The test compares `AGENTS.md` only when it exists. For each other file, the test fails
when the file is missing and the compose has something for it to list.
The test suite runs every fixture and validates every document against the schemas, so the
schema, the fixtures and the reader cannot drift apart. Write the fixture, watch it fail,
then change the code.

A test is hermetic: `t.TempDir` for the tree, `t.Chdir` for the working directory,
`t.Setenv` for `HOME` and `GIT_CONFIG_GLOBAL`, and a local `user.name` in any checkout it
creates. No test reads the machine's git identity, the `gh` CLI, or the network. Name a test
for the behaviour it pins, not for the function it calls.

## Doc comments

Every package and every exported name has a doc comment, and CI fails without one. The
conventions, beyond what `revive` can check:

- The first sentence starts with the name and is a complete sentence: `Compose reads ...`,
  `Stack is ...`. A package comment starts `Package x `.
- A package comment states what the package owns, the words it defines, how a caller uses
  it, and the invariants a caller must not break. It goes in `doc.go` when it runs past
  about eight lines.
- Exported struct fields have a comment when the name alone does not settle what goes in
  them, in what format, or who sets them.
- Unexported types, and unexported functions longer than a few lines, are documented too.
  The comment states why the code exists or what is subtle in it, never what the next line
  does.
- Describe what the code does, including what it refuses, what it overwrites, what it leaves
  behind, and which errors a caller matches with `errors.Is` or `errors.As`.
- Link identifiers as `[Stack]`, `[stack.Load]`. Indent code blocks with a tab, write
  lists as two spaces and a dash, and wrap at 90 columns.

One vocabulary, no synonyms: **runtime** is the program that runs the harness, such as
Claude Code; **stack** is `qory-stack.yaml`, the ordered modules and the target for one kind
of work; **configuration** is `qory.yaml`, the repository's document at its root and
the machine's elsewhere, whose `harness` section selects the stack a checkout extends and
the modules it appends; **manifest** is `qory-module.yaml`; **base** is the stack a
checkout extends; **module**, **source**, **entry**, **kind**, **variant**, **exclude**,
**collision**, **home**, **checkout**, **link**, **pin** and **report** mean what
`contracts/harness/v1/README.md` defines them to mean. A runtime is never a provider, a
tool or a vendor; a configuration is never a setting file or a preference.

The command reference under `docs/commands/` is generated: run
`go run ./internal/gendocs docs/commands` after changing a command and commit the result.

## Releases

A release is a tag on a branch named after it, `v0.3.0`, opened as one pull request. That
branch adds the release's section to `CHANGELOG.md`, `[X.Y.Z] - YYYY-MM-DD` with the day
the tag lands and a compare link at the foot of the file; a fix that goes to `main`
outside a release branch goes under `[Unreleased]` until the next one. Anything a person
upgrading has to do stands under Upgrading in the section. The release workflow takes that
section as the release body, above the commit list goreleaser writes, and refuses a tag
whose version has no section; `scripts/changelog-section.sh 0.3.0` prints the section it
takes. Pushing `vX.Y.Z` to the GitHub mirror runs `.github/workflows/release.yml`, which
runs the Go tests, then publishes the release's images. Only when all six are published does
it build the archives for macOS and Linux with goreleaser, publish them with their
checksums, and update the Homebrew cask when `HOMEBREW_TAP_TOKEN` is set and the version is
not one such as `0.14.0-rc.1`. Check the configuration before tagging:

```sh
goreleaser check
goreleaser build --snapshot --clean --single-target
```

`qory version` reports the version without the `v`, `0.2.0` for the tag `v0.2.0`, in a
release build and in a source build at that tag; a source build between tags reports the
pseudo-version Go stamped, and one without version control reports the commit alone. The
`source` row, `release` or `source`, distinguishes the two kinds of build, and
`qory version --json` prints every field as one object for a script.

The `Dockerfile` at the root builds an image that holds qory's static Linux build alone,
at `/qory/qory`, mode 0555, for linux/amd64 and linux/arm64. The image is copied from, not
run. `scripts/build-image.sh [commit]` builds it from a commit of a clean tree into
`dist/image/` and prints the digest of each platform's image and of the index. A push to
the branch `prerelease` runs `.github/workflows/prerelease.yml`, which publishes the image
of the pushed commit to the public package `ghcr.io/qoryai/qory-prerelease`, tagged
`sha-<the commit's first 7 characters>`, and prints the index digest in the run's summary.
To take the binary out of an image:

```sh
id=$(docker create --platform linux/arm64 ghcr.io/qoryai/qory-prerelease@sha256:<digest>)
docker cp "$id:/qory/qory" ./qory
```

The same run publishes five more images of the pushed commit, each tagged
`sha-<the commit's first 7 characters>`, with its index digest in the run's summary:

- `images/agent`, the image a walled run of Claude Code runs in, to the public package
  `ghcr.io/qoryai/qory-agent-prerelease`. Each platform's image is built on a runner of
  that platform and passes `qory image check`, with the qory of the same commit, before
  the tag.
- `images/gateway`, which runs `qory gateway` as the user 65532, to the public package
  `ghcr.io/qoryai/qory-gateway-prerelease`. It is built FROM the image of qory's build, by
  digest.
- `images/agent-docker`, the agent image with nested Docker, to the public package
  `ghcr.io/qoryai/qory-agent-docker-prerelease`. It is built FROM the agent image of the
  same run, by digest.
- `images/prebuild`, the image a run builds its target's image in, to the public package
  `ghcr.io/qoryai/qory-prebuild-prerelease`. It is built FROM the agent-docker image of
  the same run, by digest.
- `images/machine`, the image of a machine that runs one run, to the public package
  `ghcr.io/qoryai/qory-machine-prerelease`. It is built FROM the agent-docker image of the
  same run, by digest, and contains the agent-docker and prebuild images and the qory of
  the same run.

Each platform's agent-docker and prebuild image is built on a runner of that platform and
passes `qory image check`, with the qory of the same commit, before the tag.

The agent, agent-docker and prebuild images are built again only when something that goes
into them or into a project's image changed, and at the first publish of a week, with the
Debian packages of that week's Monday. Otherwise the run tags the images that an earlier
run built, with the same digests, and checks them again. `scripts/image-inputs.sh` has the
list of what counts.

The six pre-release packages are public, so `docker pull` and `docker create` need no
login or token. A new package starts private: after its first push, set it to public in
its package settings on GitHub. Pull any by its index digest:

```sh
docker pull ghcr.io/qoryai/qory-agent-prerelease@sha256:<digest>
docker pull ghcr.io/qoryai/qory-gateway-prerelease@sha256:<digest>
docker pull ghcr.io/qoryai/qory-agent-docker-prerelease@sha256:<digest>
docker pull ghcr.io/qoryai/qory-prebuild-prerelease@sha256:<digest>
docker pull ghcr.io/qoryai/qory-machine-prerelease@sha256:<digest>
```

A release tag publishes the same six images from the tag's commit, to packages without the
ending `-prerelease`: `ghcr.io/qoryai/qory`, `qory-agent`, `qory-gateway`,
`qory-agent-docker`, `qory-prebuild` and `qory-machine`. The tag `v0.14.0` tags each image
`0.14.0`, `0.14` and `latest`, and `v0.14.0-rc.1` tags it `0.14.0-rc.1` alone. In them,
`qory version` reports the release's version. Both workflows call
`.github/workflows/publish-images.yml`, so each pre-release runs the steps of a release.

Commit messages state what changed and why it was needed, in the imperative.
