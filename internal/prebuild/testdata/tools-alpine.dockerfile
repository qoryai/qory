FROM qory-prebuild-test:base
USER 0:0
COPY --chown=0:0 parsers /opt/qory/parsers
RUN set -eu \
 && : 2026-12-28 \
 && rm -rf /var/cache/apk/* \
 && { apk update || true; } \
 && { ls /var/cache/apk/APKINDEX.* >/dev/null 2>&1 \
      || { echo "Check that the build can reach the package sources of the base image." >&2; echo "no package list could be downloaded from any of them" >&2; exit 1; }; } \
 && apk upgrade $(apk upgrade --help 2>&1 | grep -o -m1 -e --force-missing-repositories) \
 && apk add chromium ffmpeg font-noto font-noto-cjk font-noto-emoji ca-certificates curl iptables nodejs \
 && rm -rf /var/cache/apk/* \
 && find /usr/lib/chromium -xdev -type f \( -perm -4000 -o -perm -2000 \) -exec chmod ug-s {} +
RUN set -eu \
 && v="$(node --version)" \
 && major="${v#v}" && major="${major%%.*}" \
 && minor="${v#v*.}" && minor="${minor%%.*}" \
 && { [ "$major" -gt 20 ] || { [ "$major" -eq 20 ] && [ "$minor" -ge 19 ]; } \
      || { echo "use a base image whose nodejs package is node 20.19 or later: it installs node $v" >&2; exit 1; }; }
RUN test -e /usr/local/bin/node || ln -s "$(command -v node)" /usr/local/bin/node
RUN set -eu \
 && case "$(apk --print-arch)" in \
      x86_64) docker_dir=x86_64; docker_sum=6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9; compose_arch=x86_64; compose_sum=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359 ;; \
      aarch64) docker_dir=aarch64; docker_sum=99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f; compose_arch=aarch64; compose_sum=e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce ;; \
      *) echo "Use an amd64 or arm64 image: apk --print-arch prints $(apk --print-arch)" >&2; exit 1 ;; \
    esac \
 && status="$(curl --silent --show-error --proto '=https' --proto-redir '=https' --max-redirs 0 --retry 3 --output /tmp/docker.tgz --write-out '%{http_code}' "https://download.docker.com/linux/static/stable/$docker_dir/docker-29.10.2.tgz" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach download.docker.com." >&2; echo "the download of https://download.docker.com/linux/static/stable/$docker_dir/docker-29.10.2.tgz returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$docker_sum  /tmp/docker.tgz" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of docker-29.10.2.tgz is not Docker 29.10.2" >&2; exit 1; }; } \
 && tar -xzf /tmp/docker.tgz -C /usr/local/bin --strip-components=1 --no-same-owner \
      docker/dockerd docker/containerd docker/containerd-shim-runc-v2 docker/runc \
      docker/docker-init docker/docker-proxy docker/docker \
 && status="$(curl --silent --show-error --location --proto '=https' --proto-redir '=https' --max-redirs 5 --retry 3 --output /tmp/docker-compose --write-out '%{http_code}' "https://github.com/docker/compose/releases/download/v5.8.1/docker-compose-linux-$compose_arch" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach github.com and release-assets.githubusercontent.com." >&2; echo "the download of https://github.com/docker/compose/releases/download/v5.8.1/docker-compose-linux-$compose_arch returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$compose_sum  /tmp/docker-compose" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of docker-compose-linux-$compose_arch is not Compose 5.8.1" >&2; exit 1; }; } \
 && install -D -m 0755 -o 0 -g 0 /tmp/docker-compose /usr/local/lib/docker/cli-plugins/docker-compose \
 && rm -f /tmp/docker.tgz /tmp/docker-compose
USER 1234:2345
RUN set -eu \
 && { test "$(command -v chromium)" = /usr/bin/chromium \
      || { echo "Install chromium at /usr/bin/chromium: command -v chromium prints '$(command -v chromium)'" >&2; exit 1; }; } \
 && echo "chromium: $(chromium --version)" \
 && echo "ffmpeg: $(ffmpeg -version | head -n 1)" \
 && echo "ffprobe: $(ffprobe -version | head -n 1)" \
 && echo "dockerd: $(dockerd --version)" \
 && echo "docker: $(docker --version)" \
 && { env -u DOCKER_CONFIG docker compose version >/dev/null \
      || { echo "Install the Compose plugin at /usr/local/lib/docker/cli-plugins/docker-compose: docker compose version fails" >&2; exit 1; }; } \
 && echo "compose: $(env -u DOCKER_CONFIG docker compose version)" \
 && { node --version >/dev/null \
      || { echo "Use a base image whose node runs as the wall user, 20.19 or later: node --version fails" >&2; exit 1; }; } \
 && echo "node: $(node --version)" \
 && for pkg in $(node -p "Object.keys(require('/opt/qory/parsers/package.json').dependencies).join(' ')"); do \
      dir="/opt/qory/parsers/node_modules/$pkg"; \
      node -e "require('module').createRequire('/opt/qory/parsers/')('$pkg')" \
        || { echo "Use a base image with node 20.19 or later: require of $pkg from /opt/qory/parsers fails" >&2; exit 1; }; \
      want="$(node -p "require('/opt/qory/parsers/package.json').dependencies['$pkg']")"; \
      have="$(node -p "require('$dir/package.json').version")"; \
      [ "$have" = "$want" ] \
        || { echo "Run npm ci in parsers/: $pkg is $have, not $want" >&2; exit 1; }; \
      echo "$pkg: $have"; \
    done \
 && node -e 'const fs = require("fs"), g = "/opt/qory/parsers/grammars/"; \
      const { Parser, Language } = require("module").createRequire("/opt/qory/parsers/")("web-tree-sitter"); \
      (async () => { \
        await Parser.init(); \
        const p = new Parser(), names = []; \
        for (const [name, e] of Object.entries(JSON.parse(fs.readFileSync(g + "grammars.json")))) { \
          try { \
            p.setLanguage(await Language.load(fs.readFileSync(g + e.file))); \
            if (!["// c\n", "# c\n", "<?php // c\n"].some((s) => p.parse(s).rootNode.descendantsOfType(e.comment_types).length === 1)) \
              throw new Error("it parses no comment of " + e.comment_types.join(", ")); \
          } catch (err) { console.error("Use a base image with node 20.19 or later: the grammar of " + name + " in " + g + " fails: " + err.message); process.exit(1); } \
          names.push(name); \
        } \
        console.log("grammars: " + names.join(" ")); \
      })();' \
 && bad="$(find /opt/qory/parsers ! -type l \( -perm /022 -o ! -user root \) -print -quit)" \
 && { test -z "$bad" || { echo "Set root and mode 0755 or 0644 in /opt/qory/parsers: $bad is not" >&2; exit 1; }; } \
 && { ! sh -c ': >> /opt/qory/parsers/package.json' 2>/dev/null \
      || { echo "Make /opt/qory/parsers read-only for every user but root: the wall user changed a file there" >&2; exit 1; }; }
