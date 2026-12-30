# machine: the image of a machine that runs one run. A host starts one container of it
# for each run, and deletes the container after it. It is agent-docker with qory's
# static Linux build at /usr/local/bin/qory, the user qory in the group docker, the images
# agent-docker and prebuild in one archive, and the start script qory-machine-start as the
# entry point.
#
# The container starts as root and must be allowed to run a Docker daemon. The start script
# reads its input from /run/qory-machine-start, and its header lists the files. Volumes
# belong at /var/lib/docker and /var/lib/qory-machine. A stop needs more than 30 seconds,
# since qory run pushes the agent's work after SIGTERM. docs/run.md, "The machine image",
# describes all of it.
#
# The archive comes from outside this folder, as the named build context images: one
# docker save of both images, under the names qory-agent-docker and qory-prebuild, so the
# layers they share are in it once. Build it from qory's image, agent-docker and prebuild,
# all three of the same commit:
#
#	docker save --output <folder>/images.tar qory-agent-docker qory-prebuild
#	docker build -t qory-machine --build-context images=<folder> images/machine

# The image built from the Dockerfile at the root: by digest, or qory, a local tag of it.
ARG QORY_IMAGE=qory
ARG BASE=qory-agent-docker

FROM ${QORY_IMAGE} AS build

FROM ${BASE}
ARG BASE

# The group of Docker's socket, and the folders that the start script writes to or gives
# to qory. qory writes a registry's certificate to /etc/docker/certs.d for a pull. The uid
# and the gid of qory are fixed, since wall.user in the machine's forager.yaml has them.
RUN groupadd --system docker \
 && groupadd --gid 1001 qory \
 && useradd --uid 1001 --gid 1001 --create-home --home-dir /home/qory --groups docker qory \
 && install -d -m 0755 /etc/docker /etc/qory /var/lib/docker /var/lib/qory-machine \
 && install -d -m 0755 -o qory -g qory /etc/docker/certs.d \
 && install -d -m 0700 -o qory -g qory /home/qory/.config /home/qory/.config/qory

COPY --from=images images.tar /usr/local/share/qory-machine/images.tar
COPY --from=build /qory/qory /usr/local/bin/qory
COPY --chmod=0755 qory-machine-start /usr/local/libexec/qory/qory-machine-start

ENV QORY_NO_UPDATE_CHECK=1

# The programs that the start script runs, qory as its user, and the two names in the
# archive.
RUN for program in base64 cat chmod chown df docker dockerd git head install iptables jq openssl sed setpriv tail tr yq; do \
      command -v "$program" > /dev/null || { echo "$program is not on PATH" >&2; exit 1; }; \
    done \
 && HOME=/home/qory setpriv --reuid=qory --regid=qory --init-groups -- qory version \
 && tar -xOf /usr/local/share/qory-machine/images.tar manifest.json \
    | jq -e '[.[].RepoTags[]] | sort == ["qory-agent-docker:latest", "qory-prebuild:latest"]' > /dev/null

ENTRYPOINT ["/usr/local/libexec/qory/qory-machine-start"]

LABEL org.opencontainers.image.title="machine" \
      org.opencontainers.image.description="A machine for one run of qory: Docker, qory and the agent's images, started from a run code." \
      org.opencontainers.image.source="https://github.com/qoryai/qory" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.base.name="${BASE}"
