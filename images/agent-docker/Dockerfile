# agent-docker: the agent image with nested Docker. It is agent with
# Docker's daemon, its containerd and runc, the docker command and the Compose plugin,
# from Docker's static release, and iptables for the daemon's networks.
#
# The image starts nothing. Defined in wall.images with docker: true, under a runtime
# that runs a daemon without privileges, such as sysbox-runc, the wall starts it with
# qory run nest as its entry point: qory's helper starts dockerd as the enclosure's root,
# on /var/run/docker.sock alone and with the system's directories alone as its PATH, then
# runs the agent as its user. So every program the daemon runs is in /usr/local/bin or
# /usr/sbin, and there is no entry point here, no daemon.json, nothing that listens on a
# port, and no volume for /var/lib/docker, which the wall gives a volume of the run's.
# The helper makes /run/qory, where it writes the agent's docker configuration, itself.
# qory image check reports the image as able to carry a Docker.
#
# Build it FROM agent, from a checkout of qory at the commit qory version prints:
#
#	docker build -t qory-agent-docker --build-arg BASE=qory-agent images/agent-docker

ARG BASE=qory-agent
# The Debian the downloads are checked on, on the machine that builds.
ARG FETCH_IMAGE=public.ecr.aws/docker/library/debian:trixie-20260918-slim@sha256:a99cfc517144bc59b1978475ec53b46ecabec7e43635402ee5b77cc54cd1b20a
# The Debian snapshot the packages come from, agent's.
ARG DEBIAN_SNAPSHOT=20261228T000000Z
# Docker's static binaries. The sums are the docker-<version>.tgz.sha256 files beside the
# archives on download.docker.com, one per architecture, confirmed with shasum -a 256 on
# the downloaded archives on 2026-12-28.
ARG DOCKER_VERSION=29.10.2
ARG DOCKER_SHA256_AMD64=6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9
ARG DOCKER_SHA256_ARM64=99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f
# The Compose plugin, from the docker/compose GitHub release. The sums are the release's
# docker-compose-linux-x86_64.sha256 and docker-compose-linux-aarch64.sha256 files,
# confirmed with shasum -a 256 on the downloaded binaries on 2026-12-28.
ARG COMPOSE_VERSION=5.8.1
ARG COMPOSE_SHA256_AMD64=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359
ARG COMPOSE_SHA256_ARM64=e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce

FROM --platform=$BUILDPLATFORM ${FETCH_IMAGE} AS docker-amd64
ARG DOCKER_VERSION
ARG DOCKER_SHA256_AMD64
ARG COMPOSE_VERSION
ARG COMPOSE_SHA256_AMD64
ADD https://download.docker.com/linux/static/stable/x86_64/docker-${DOCKER_VERSION}.tgz /tmp/docker.tgz
ADD https://github.com/docker/compose/releases/download/v${COMPOSE_VERSION}/docker-compose-linux-x86_64 /tmp/docker-compose
RUN echo "${DOCKER_SHA256_AMD64}  /tmp/docker.tgz" | sha256sum -c - \
 && echo "${COMPOSE_SHA256_AMD64}  /tmp/docker-compose" | sha256sum -c - \
 && mkdir -p /out /plugin \
 && install -m 0755 /tmp/docker-compose /plugin/docker-compose \
 && tar -xzf /tmp/docker.tgz -C /out --strip-components=1 --no-same-owner \
      docker/dockerd docker/containerd docker/containerd-shim-runc-v2 docker/runc \
      docker/docker-init docker/docker-proxy docker/docker

FROM --platform=$BUILDPLATFORM ${FETCH_IMAGE} AS docker-arm64
ARG DOCKER_VERSION
ARG DOCKER_SHA256_ARM64
ARG COMPOSE_VERSION
ARG COMPOSE_SHA256_ARM64
ADD https://download.docker.com/linux/static/stable/aarch64/docker-${DOCKER_VERSION}.tgz /tmp/docker.tgz
ADD https://github.com/docker/compose/releases/download/v${COMPOSE_VERSION}/docker-compose-linux-aarch64 /tmp/docker-compose
RUN echo "${DOCKER_SHA256_ARM64}  /tmp/docker.tgz" | sha256sum -c - \
 && echo "${COMPOSE_SHA256_ARM64}  /tmp/docker-compose" | sha256sum -c - \
 && mkdir -p /out /plugin \
 && install -m 0755 /tmp/docker-compose /plugin/docker-compose \
 && tar -xzf /tmp/docker.tgz -C /out --strip-components=1 --no-same-owner \
      docker/dockerd docker/containerd docker/containerd-shim-runc-v2 docker/runc \
      docker/docker-init docker/docker-proxy docker/docker

FROM docker-${TARGETARCH} AS docker

FROM ${BASE}
ARG BASE
ARG DEBIAN_SNAPSHOT

# From the snapshot, as in agent.
RUN apt="-o Dir::Etc::SourceList=/tmp/snapshot.sources -o Dir::Etc::SourceParts=- -o Acquire::Check-Valid-Until=false" \
 && sed -e "s|^URIs: http://deb.debian.org/debian-security\$|URIs: http://snapshot.debian.org/archive/debian-security/${DEBIAN_SNAPSHOT}|" \
        -e "s|^URIs: http://deb.debian.org/debian\$|URIs: http://snapshot.debian.org/archive/debian/${DEBIAN_SNAPSHOT}|" \
        /etc/apt/sources.list.d/debian.sources > /tmp/snapshot.sources \
 && ! grep -q deb.debian.org /tmp/snapshot.sources \
 && apt-get $apt update \
 && apt-get $apt install -y --no-install-recommends iptables \
 && rm -rf /var/lib/apt/lists/* /tmp/snapshot.sources \
 && find / -xdev -type f \( -perm -4000 -o -perm -2000 \) -exec chmod ug-s {} +

COPY --from=docker /out/ /usr/local/bin/
# The agent's docker configuration is /run/qory/docker, which has no cli-plugins folder, so
# docker finds the plugin in this system folder.
COPY --from=docker /plugin/docker-compose /usr/local/lib/docker/cli-plugins/docker-compose

# iptables is only found here, by its file and its package, not run.
RUN dockerd --version \
 && containerd --version \
 && runc --version \
 && docker --version \
 && docker compose version \
 && test -x /usr/sbin/iptables && dpkg-query -W iptables

LABEL org.opencontainers.image.title="agent-docker" \
      org.opencontainers.image.description="Qory's agent image with nested Docker: a Docker daemon the wall starts under a nested runtime." \
      org.opencontainers.image.base.name="${BASE}"
