# Runs of a node pool

`qory run pool` runs a node pool's runs on this machine. It starts each run in `work/` of
the run's folder, `pool/runs/<dispatch id>` in qory's state directory, with `qory run
--run-code-file /dev/fd/3 --gateway <gateway_url> --home <the run's folder>/home`. The run
composes its harness under `home/` of that folder, outside `work/`. Once the run ends,
the pool removes the run's folder and the harness home in it, so no later run on the
machine reads that harness.

A run can outlast the pool: after a crash of the pool, or after a second SIGINT or
SIGTERM, which ends the pool at once. The pool locks `run.lock` in the run's folder
before the run starts, and passes the lock's file to `qory run` as descriptor 4. The
lock stays held while `qory run`, or a program it started, still runs. `qory run`
starts in a new session, whose id is its process id. Once `qory run` started, the pool
writes that id and the start of `qory run` to `run.session` beside the lock: on Linux,
field 22 of `/proc/<pid>/stat` in clock ticks, and on macOS the process's start as
seconds and microseconds. When the pool starts, before it acts on a run of the
journal, it checks that run's lock:

1. If the lock is held, the pool stops the run: it logs `a qory run of the dispatch is
   left from before the pool started, so the pool stops it`, and sends SIGTERM to each
   process of the run's session, in any process group. If the run still holds the
   lock 30 seconds later, the pool lists the session's processes again and sends
   SIGKILL to each, up to 3 times while new processes appear. While the run stops, it
   counts against `pool.runs`. Before each signal, the pool checks that the session is
   the run's:
   - A process of the session was in an earlier list of it that the pool proved to be
     the run's, and has the same start as then. The session has had processes since
     then, and no process gets the id of a session that has processes.
   - The process whose id is in `run.session` has the start in `run.session`: it is
     `qory run`.
   - On Linux, no process has that id, and a process of the session has `run.lock`
     open, matched by device and inode in `/proc/<pid>/fd`. On macOS, the pool does
     not read which files a process has open, so a session whose `qory run` ended
     before the pool started gets no signal.

   Otherwise the pool sends no signal, or no further signal once SIGTERM went out, and
   waits 30 seconds for the lock: a process with another start has the id, the session
   has no process, or none of its processes was in an earlier proven list or has
   `run.lock` open. A program that the run starts in a new session, as `setsid` does,
   is outside the run's session and gets no signal.
2. If the lock is still held after these waits, the pool logs `stop the programs that
   hold run.lock in the dispatch's folder, then restart the pool: a qory run left from
   before the pool started still holds that lock, so the pool keeps the dispatch for its
   next start and reports no gone`. The run keeps its place in `pool.runs`. If the pool
   cannot try the lock, for example because `run.lock` is a link, it logs ``make
   `<the run's folder>/run.lock` a regular file the pool's user can open, then restart
   the pool: the pool could not lock it (<error>), so it keeps the dispatch for its
   next start and reports no gone``. If the pool is stopped
   during the waits, the waits end, and the pool keeps the dispatch for its next start.
3. Once the lock is free, the pool removes the containers and networks the run's wall
   left, as `qory run resend` does. If the removal fails, the pool logs `remove the
   containers and networks with the label dev.qory.run=<run_id> from the container
   engine: the removal of the wall of a qory run left from before the pool started
   failed; the pool reports the machine as gone all the same`.
4. The pool reports the run's machine as gone.

The `pool` section of the pool's `forager.yaml` sets what the pool runs by:

```yaml
pool:
  runs: 1                             # how many runs this host runs at once; 1 when not set
  registry: localhost:5001/qory-env   # the image name the builds are pushed under
  run_config: /etc/qory/pool-runs     # each run's XDG_CONFIG_HOME, an absolute path
```

Without `pool.runs`, the pool runs one run at a time on this machine. With `pool.runs`
above 1, runs share the machine's processors, memory, disk and network at once, so the
runs' `forager.yaml`, `<pool.run_config>/qory/forager.yaml`, must limit the processes and
the memory of each run's containers (see Limits in [The wall](run.md#the-wall)):

```yaml
wall:
  pids_limit: 4096                    # at most 4096 processes in each container
  memory: 14g                         # at most 14 GB of memory in each container
```

If `pool.runs` is above 1, set `wall.pids_limit` and `wall.memory` in the runs'
`forager.yaml`; otherwise the pool exits 2 before its first claim, with this error:

```text
set wall.pids_limit and wall.memory in <pool.run_config>/qory/forager.yaml: with pool.runs above 1, runs share this machine, and a run without both limits can take the processes and memory the others need
```

Each run's `HOME` is `home-user/` of the run's folder, mode `0700`, which the pool makes
empty and removes with the folder. `XDG_CONFIG_HOME` stays `pool.run_config`. So a run
reads none of these files under the `HOME` of the user the pool runs as:

- the registry logins of `~/.docker/config.json`;
- the Docker contexts of `~/.docker`: set `DOCKER_HOST` for an engine other than the
  default;
- the git configuration of `~/.gitconfig`.

A run still reads `pool.run_config`, and the files that its `forager.yaml` names, also
when they are under that `HOME`.

The pool stops before its first claim when the runs' `forager.yaml` sets `wall.mounts`,
since every run would see the paths it lists, with exit 2:

```text
remove wall.mounts from <pool.run_config>/qory/forager.yaml: every run of the pool would see the paths it lists, so the runs would share them
```

The pool also stops before its first claim, with exit 2, when the runs' `forager.yaml`
sets no `wall.engine_proxy_file`, so that the engine pulls each run's image through that
run's gateway (see The engine proxy in [The wall](run.md#the-wall)):

```text
set wall.engine_proxy_file in <pool.run_config>/qory/forager.yaml, as The engine proxy in docs/run.md shows: without it, the engine pulls each run's image over this machine's network, not through the run's gateway
```

When the runs' `forager.yaml` sets `wall.prebuild_image`, each claim sends the `ref` of
the `wall.images` entry it names, so Qory Apiary builds again a target's image that
another prebuild image built. The pool stops before its first claim, with exit 2, when
that `ref` is not pinned by its digest:

```text
<the pool's forager.yaml>: pool.run_config is <pool.run_config>, whose forager.yaml's wall.images.<name>.ref is not pinned by its digest, name@sha256: and 64 lower-case hexadecimal digits, with no tag
```

Before its first claim, `qory run pool` checks that a container on the engine's default
bridge network cannot reach `169.254.169.254` or `fd00:ec2::254`, the addresses of a cloud
metadata service. It runs one container, removed when it ends, from `wall.image` of the
runs' `forager.yaml`, on the default bridge network, as `wall.user`, with
`--cap-drop ALL`, `--security-opt no-new-privileges` and `--pull never`, and its
`docker` gets an empty `HOME`, as a run's does. The container runs the check with qory's
Linux build, mounted read-only: `wall.helper`, or this qory on Linux. `wall.image` needs no
program for the check. The container
tries a TCP connection to `169.254.169.254:80` and one to `[fd00:ec2::254]:80`, and gives
up each after 2 seconds. The connection to `[fd00:ec2::254]:80` can succeed only when the
Docker daemon enables IPv6 on the default bridge network; without IPv6, it fails whatever
the host's rules are. If either connection succeeds within its 2 seconds, the pool exits 1
and claims no run:

```text
drop 169.254.169.254 and fd00:ec2::254 in the raw table before Docker starts: a container on the default bridge network connected to 169.254.169.254:80, the cloud metadata service, so the pool claims no run
```

Add these rules on the host before Docker starts, such as from a unit that runs before
`docker.service`:

```sh
iptables -w -t raw -I PREROUTING -d 169.254.169.254 -j DROP
iptables -w -t raw -I OUTPUT -d 169.254.169.254 -j DROP
ip6tables -w -t raw -I PREROUTING -d fd00:ec2::254 -j DROP
ip6tables -w -t raw -I OUTPUT -d fd00:ec2::254 -j DROP
```

The raw table runs before the nat and filter rules that Docker writes. The PREROUTING
rules match the packets that arrive from containers on a Docker bridge, and the OUTPUT
rules match the packets that the host's processes send. The check runs once Docker runs,
so it does not show whether the rules were in place before Docker started.

If the check cannot run, the pool exits 1 and claims no run, with one of these errors:

- `pull <wall.image> onto this machine, and check that the container engine runs: the
  container that checks the cloud metadata service exited <status>: <docker's last
  line>`. The check never pulls the image, so pull `wall.image` before the pool starts.
- `install <program>, or set wall.command in the runs' forager.yaml: the start of
  <program> for the check of the cloud metadata service failed: <error>`, where
  `<program>` is `wall.command`, or `docker` when that is not set.
- `check that the container engine runs: the check of the cloud metadata service did not
  end within 2m0s`.
- `set wall.helper in the runs' forager.yaml to a path with no comma or quote: qory's
  Linux build <wall.helper> holds a comma or a quote and cannot be mounted`.
- `<wall.helper> is an earlier release of qory; set wall.helper to the Linux build of this
  qory`.

If the pool runs on a system other than Linux and the runs' `forager.yaml` sets no
`wall.helper`, the pool exits 2 before the check, with the error a run gets: `the container
runs qory's Linux build as its relay, its hook forwarder and what starts nested Docker, and
this is the <system> build; set wall.helper in forager.yaml to the Linux one`.

## What the runs of a pool share

The runs of a pool on one machine share these:

- **The kernel and the Docker engine.** Every run's containers, and the nested Docker
  inside a container of an image with `docker: true`, run on this machine's kernel and its Docker engine. An
  escape from a container to the kernel or to the engine reaches every run on the
  machine.
- **The user.** Every run's `qory run` runs as the user the pool runs as, with a separate
  `HOME`, `home-user/` of the run's folder under `pool/runs/<dispatch id>`. Every session
  of a run runs in its container as `wall.user`.
- **The machine's resources.** With `pool.runs` above 1, runs at the same time share the
  processors, memory, disk and network bandwidth. `wall.pids_limit` and `wall.memory`
  limit the processes and memory of the container each session of a run runs in. No
  setting limits a run's disk or bandwidth, or the size of a run's nested Docker.

The runs of a pool share none of these:

- **The run's folder**: its checkout, state, harness home and `HOME`. The pool removes the
  folder when the run ends.
- **A registry login.** No run reads `~/.docker/config.json` of the user the pool runs
  as. When the run's policy has a credential for a registry, the run's gateway sets it on
  the requests the credential covers.
- **A run's nested Docker**: its images, its build cache and its containers. They go with
  the wall when the run closes, and this machine's Docker engine holds none of them.

A run whose image sets `docker: true`, or that builds its target's image and so opens in
the image of `wall.prebuild_image`, needs Docker Engine 28 or later and a runtime for
nested Docker: [Sysbox](https://github.com/nestybox/sysbox), which runs on Linux only, or
`runc` where the pool and its Docker engine run in a pod with `hostUsers: false` (see
[Nested Docker](run.md#nested-docker)). Under `runc`, whoever writes an image can take the keys
of the pool's other runs too. A pool whose runs use no such image needs no Sysbox.
