# Review-roster canary image: the REAL OpenCode runtime at one PINNED upstream tag.
#
# OpenCode is installed from the release asset of the tag below, published by the
# upstream repository `anomalyco/opencode` (the former `sst/opencode` name still
# resolves to a distinct, stale repository — do not use it). The asset digest is
# the one GitHub publishes for the release (`assets[].digest` on the release API),
# and the build FAILS unless `opencode --version` prints exactly the pinned tag.
#
# The image carries only the runtime environment: OpenCode, Node (the driver and
# the scripted model are plain ESM, no dependencies), git, Python 3 (the harness
# sys-scripts) and ripgrep. The suite itself is bind-mounted at run time, so the
# image does not need rebuilding when the suite changes. The canary runs the
# container with `--network none`: no paid model call is possible, by construction.
FROM node:22-bookworm-slim

ARG OPENCODE_VERSION=1.19.6
ARG OPENCODE_REPO=anomalyco/opencode
ARG OPENCODE_ASSET=opencode-linux-x64.tar.gz
# sha256 of opencode-linux-x64.tar.gz as published on
# https://api.github.com/repos/anomalyco/opencode/releases/tags/v1.19.6
ARG OPENCODE_ASSET_SHA256=47734e08968b30cc22a0bffb6d9feeed76ad4aa743213a12122040392d09a057

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates \
      curl \
      git \
      python3 \
      ripgrep \
 && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL -o /tmp/opencode.tar.gz \
      "https://github.com/${OPENCODE_REPO}/releases/download/v${OPENCODE_VERSION}/${OPENCODE_ASSET}" \
 && echo "${OPENCODE_ASSET_SHA256}  /tmp/opencode.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/opencode.tar.gz -C /usr/local/bin opencode \
 && rm -f /tmp/opencode.tar.gz \
 && chmod 0755 /usr/local/bin/opencode \
 && echo "opencode --version => $(opencode --version)" \
  && test "$(opencode --version)" = "${OPENCODE_VERSION}"

# Dependencies that OpenCode itself installs in the BACKGROUND at startup: it
# runs `npm install @opencode-ai/plugin@<version>` into every config directory
# (the project's .opencode/ and the global config dir), and plugin
# initialisation WAITS for that install. With no network the wait never ends
# (`opencode run` stalls before its first request, printing nothing), and the
# harness's .opencode/tools/plan-state.js statically imports
# `@opencode-ai/plugin`, so a run cannot start until the package resolves from
# the project's .opencode/. The image therefore ships the pinned set once; the
# driver copies it into the fenced fixture, which turns OpenCode's own install
# check into an offline no-op. The tree-sitter versions mirror the harness
# template's .opencode/package.json (the shell-guard engine).
ARG TREE_SITTER_BASH=0.25.0
ARG WEB_TREE_SITTER=0.25.10
RUN npm install --prefix /opt/canary-deps --ignore-scripts --no-audit --no-fund \
      "@opencode-ai/plugin@${OPENCODE_VERSION}" \
      "tree-sitter-bash@${TREE_SITTER_BASH}" \
      "web-tree-sitter@${WEB_TREE_SITTER}" \
 && npm cache clean --force

LABEL org.opencontainers.image.title="vh-agent-harness review-roster canary runtime" \
      org.opencontainers.image.description="Pinned OpenCode ${OPENCODE_VERSION} (anomalyco/opencode release asset) + Node + Python 3 for tests/e2e/review-roster-canary" \
      canary.opencode.repo="${OPENCODE_REPO}" \
      canary.opencode.version="${OPENCODE_VERSION}" \
      canary.opencode.asset="${OPENCODE_ASSET}" \
      canary.opencode.asset.sha256="${OPENCODE_ASSET_SHA256}" \
      canary.deps.opencode-plugin="${OPENCODE_VERSION}" \
      canary.deps.tree-sitter-bash="${TREE_SITTER_BASH}" \
      canary.deps.web-tree-sitter="${WEB_TREE_SITTER}" \
      canary.deps.dir="/opt/canary-deps" \
      canary.image.schema="1"

# The driver passes the exact command; no shell entrypoint magic.
ENTRYPOINT []
CMD ["opencode", "--version"]
