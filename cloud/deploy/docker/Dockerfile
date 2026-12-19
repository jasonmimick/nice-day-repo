# syntax=docker/dockerfile:1.7
# Nice Day Cloud: one image for every role (D-09). Build from cloud/:
#   docker buildx build -f deploy/docker/Dockerfile --platform linux/amd64,linux/arm64 -t niceday-cloud .
# Runs as the distroless nonroot user (65532). No shell, no package manager.

ARG GO_VERSION=1.25
ARG NODE_VERSION=22

# Console (builder C): static files only, nothing Node at runtime (C-1).
# gen:api reads ../api/openapi.yaml, so the build sees api/ too.
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY api/ /src/api/
COPY web/ ./
RUN npm run build && test -f dist/index.html

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/cloud ./cmd/cloud
# Amazon RDS CA bundle for sslmode=verify-full (AWS templates set sslrootcert to it).
ADD --chmod=0444 https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem /out/etc/ssl/certs/rds-global-bundle.pem
# Writable state dir for NICEDAY_CLOUD=local (objects, KMS key file), owned by nonroot.
RUN mkdir -p /out/var/lib/niceday && chown 65532:65532 /out/var/lib/niceday && chmod 700 /out/var/lib/niceday

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/jasonmimick/nice-day-repo" \
      org.opencontainers.image.title="niceday-cloud" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/cloud /usr/local/bin/cloud
COPY --from=build /out/etc/ssl/certs/rds-global-bundle.pem /etc/ssl/certs/rds-global-bundle.pem
COPY --from=build --chown=65532:65532 /out/var/lib/niceday /var/lib/niceday
COPY --from=web /src/web/dist /srv/web
ENV NICEDAY_ADDR=:8080 \
    NICEDAY_WEB_DIR=/srv/web \
    NICEDAY_LOCAL_DIR=/var/lib/niceday
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/cloud"]
CMD ["all"]
