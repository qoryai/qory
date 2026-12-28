FROM qory-prebuild-test:base
USER 0:0
COPY --chown=0:0 --chmod=0755 node /usr/local/bin/node
COPY --chown=0:0 parsers /opt/qory/parsers
RUN set -eu \
 && : 2026-12-28 \
 && export DEBIAN_FRONTEND=noninteractive \
 && rm -rf /var/lib/apt/lists/* \
 && { apt-get update || true; } \
 && { ls /var/lib/apt/lists/*_Packages* >/dev/null 2>&1 \
      || { echo "Check that the build can reach the package sources of the base image." >&2; echo "no package list could be downloaded from any of them" >&2; exit 1; }; } \
 && apt-get upgrade -y --with-new-pkgs -o Dpkg::Options::=--force-confold \
 && apt-get install -y --no-install-recommends ffmpeg fonts-noto-cjk fonts-noto-color-emoji fonts-noto-core ca-certificates curl unzip libfontconfig1 libfreetype6 libasound2 libatk-bridge2.0-0 libatk1.0-0 libatspi2.0-0 libcairo2 libcups2 libdbus-1-3 libdrm2 libgbm1 libglib2.0-0 libnspr4 libnss3 libpango-1.0-0 libwayland-client0 libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3 libxkbcommon0 libxrandr2 iptables \
 && apt-get clean \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt \
 && { test ! -e /usr/bin/chromium \
      || { echo "Remove /usr/bin/chromium from the base image: the build links it to Chromium in /opt/qory/chromium" >&2; exit 1; }; } \
 && case "$(dpkg --print-architecture)" in \
      amd64) archive=linux64/chrome-linux64.zip; sum=bab3d35844e4db61a3393fef2347fb6c8f41d2e8a5eaafb2aa87e4696684d859 ;; \
      arm64) archive=linux-arm64/chrome-linux-arm64.zip; sum=bf01cb7c4e50570e919d53017cd5f546c65879fe7c68ff84698ef836b2944174 ;; \
      *) echo "Use an amd64 or arm64 Ubuntu image: dpkg --print-architecture prints $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac \
 && status="$(curl --silent --show-error --proto '=https' --proto-redir '=https' --max-redirs 0 --retry 3 --output /tmp/chromium.zip --write-out '%{http_code}' "https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/$archive" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach storage.googleapis.com." >&2; echo "the download of https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/$archive returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$sum  /tmp/chromium.zip" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of $archive is not Chromium 161.0.8219.4" >&2; exit 1; }; } \
 && mkdir /tmp/chromium && unzip -q /tmp/chromium.zip -d /tmp/chromium \
 && mv /tmp/chromium/chrome-linux* /opt/qory/chromium \
 && rm -rf /tmp/chromium /tmp/chromium.zip \
 && chown -R 0:0 /opt/qory/chromium \
 && chmod -R go-w,ug-s /opt/qory/chromium \
 && ln -s /opt/qory/chromium/chrome /usr/bin/chromium
RUN set -eu \
 && case "$(dpkg --print-architecture)" in \
      amd64) docker_dir=x86_64; docker_sum=6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9; compose_arch=x86_64; compose_sum=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359 ;; \
      arm64) docker_dir=aarch64; docker_sum=99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f; compose_arch=aarch64; compose_sum=e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce ;; \
      *) echo "Use an amd64 or arm64 image: dpkg --print-architecture prints $(dpkg --print-architecture)" >&2; exit 1 ;; \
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
