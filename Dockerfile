# syntax=docker/dockerfile:1

# Both build stages run on the build machine's own architecture ($BUILDPLATFORM).
# Go cross-compiles to the target, so a multi-arch build needs no emulation.

# The build images are pinned by digest like the runtime image; Dependabot updates
# the tag and the digest together. Use an even Node line: the odd ones are not LTS.
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:454d0b047f8c94058fee4e5c4c05c6ff84eb61989321c334cbb6f343f295a9eb AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.stamped=$VERSION" -o /out/bullship ./cmd/bullship \
    && mkdir /out/data

# static:nonroot has no shell and no package manager; the user is 65532.
# Pinned by digest: update the tag and the digest together.
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/bullship /bullship
# /data is the only path the server writes to. It is owned by the runtime user,
# so a fresh volume mounted here is writable without an init step.
COPY --from=build --chown=65532:65532 /out/data /data
ENV BULLSHIP_DB=/data/bullship.db
VOLUME /data
EXPOSE 8080
USER 65532:65532
# For docker and compose. Kubernetes ignores this and uses its own probes.
HEALTHCHECK --interval=10s --timeout=3s CMD ["/bullship", "healthcheck"]
ENTRYPOINT ["/bullship"]
