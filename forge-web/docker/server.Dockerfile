# The Forge Web server image: the web server with the built UI and a Docker CLI that starts one
# sandbox container per project on the host's Docker (its socket is mounted in, see compose.yaml).
# Build from the repository root:
#   docker build -f forge-web/docker/server.Dockerfile -t forge-web .
# An optional build secret "ca" adds a proxy's CA certificate for npm, pip and Go. Behind a registry
# mirror, the four base images can be given as build arguments (e.g. mirror.gcr.io/library/...).
ARG NODE_IMAGE=node:22.12.0-bookworm-slim
ARG DOCKER_CLI_IMAGE=docker:27.5.1-cli
ARG PYTHON_IMAGE=python:3.12-slim-bookworm
ARG GO_IMAGE=golang:1.27-bookworm

FROM ${NODE_IMAGE} AS ui
WORKDIR /build/forge-web/frontend
COPY forge-web/frontend/package.json forge-web/frontend/package-lock.json ./
RUN --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export NODE_EXTRA_CA_CERTS=/run/secrets/ca; fi \
 && npm ci --no-audit --no-fund
COPY forge-web/frontend ./
# Vite writes the build next to the server package: /build/forge-web/packages/server/...
RUN npm run build

FROM ${DOCKER_CLI_IMAGE} AS docker-cli

# The host worker's wheel, which new nodes download from /install/forge_hostworker.whl (W64).
FROM ${PYTHON_IMAGE} AS hostworker-wheel
COPY forge-web/packages/hostworker /build/forge-hostworker
RUN --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export PIP_CERT=/run/secrets/ca; fi \
 && pip wheel --no-cache-dir --no-deps --wheel-dir /wheels /build/forge-hostworker

# The Go workers, which nodes and Windows machines download from /install/workers/ (UW09a): static
# programs with the server's own version, and their checksums.
FROM ${GO_IMAGE} AS go-workers
WORKDIR /build/forge-web/go
COPY forge-web/go/go.mod forge-web/go/go.sum ./
RUN --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export SSL_CERT_FILE=/run/secrets/ca; fi \
 && go mod download
COPY forge-web/go ./
COPY forge-web/packages/server/src/forge_web/__init__.py /build/version.py
RUN mkdir /workers \
 && version="$(sed -n 's/^__version__ = "\([0-9A-Za-z.+-]*\)"$/\1/p' /build/version.py)" \
 && test -n "$version" \
 && build() { \
      CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=$version" -o "/workers/$4" "$3"; \
    } \
 && build linux amd64 ./cmd/forge-hostworker forge-host-worker_linux_amd64 \
 && build linux arm64 ./cmd/forge-hostworker forge-host-worker_linux_arm64 \
 && build windows amd64 ./cmd/forge-winworker forge-win-worker_windows_amd64.exe \
 && build windows arm64 ./cmd/forge-winworker forge-win-worker_windows_arm64.exe \
 && cd /workers \
 && sha256sum forge-* > SHA256SUMS

# The versions the tests ran with (uv.lock), as constraints for pip: without them an image gets the
# newest release of every dependency, tested by nobody (tree-sitter-language-pack 2.1 broke the build).
FROM ${PYTHON_IMAGE} AS locked
COPY --from=ghcr.io/astral-sh/uv:0.11.32 /uv /usr/local/bin/
COPY pyproject.toml /build/pyproject.toml
COPY forge-web/pyproject.toml forge-web/uv.lock /build/forge-web/
COPY forge-web/packages /build/forge-web/packages
RUN uv export --project /build/forge-web --package forge-web --frozen --offline --no-dev \
      --no-emit-local --no-hashes --no-header --no-annotate --output-file /constraints.txt >/dev/null

FROM ${PYTHON_IMAGE}
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker

# The server runs as its own user; it reaches Docker through the mounted socket only.
RUN useradd --system --uid 10001 --create-home --home-dir /home/forge-web forge-web \
 && mkdir -p /data \
 && chown forge-web:forge-web /data

COPY pyproject.toml /src/forge/pyproject.toml
COPY src/forge /src/forge/src/forge
COPY forge-web/packages/sandbox /src/forge-sandbox
COPY forge-web/packages/macworker /src/forge-macworker
COPY forge-web/packages/hostworker /src/forge-hostworker
COPY forge-web/packages/winworker /src/forge-winworker
COPY forge-web/packages/server /src/forge-web
COPY --from=ui /build/forge-web/packages/server/src/forge_web/static /src/forge-web/src/forge_web/static
COPY --from=hostworker-wheel /wheels /opt/forge-web/wheels
COPY --from=go-workers /workers /opt/forge-web/workers
COPY --from=locked /constraints.txt /src/constraints.txt
# The server uses only the workers' wire formats; the workers run elsewhere. Every package of ours is named
# here by its folder: pip would look for a missing one on PyPI, where anybody can take the name.
RUN --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export PIP_CERT=/run/secrets/ca; fi \
 && python -m venv /opt/forge-web \
 && /opt/forge-web/bin/pip install --no-cache-dir -c /src/constraints.txt \
    /src/forge /src/forge-sandbox /src/forge-macworker /src/forge-hostworker \
    /src/forge-winworker /src/forge-web \
 && rm -rf /src

ENV PATH=/opt/forge-web/bin:/usr/local/bin:/usr/bin:/bin \
    FORGE_WEB_DATA_DIR=/data \
    FORGE_WEB_SERVER__HOST=0.0.0.0 \
    FORGE_WEB_SERVER__PORT=8420 \
    LANG=C.UTF-8 \
    PYTHONUNBUFFERED=1
USER forge-web
WORKDIR /home/forge-web
VOLUME ["/data"]
EXPOSE 8420
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s \
  CMD ["python", "-c", "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8420/api/health', timeout=4)"]
CMD ["forge-web", "serve"]
