# Build from the repository root: docker build -f deploy/Dockerfile -t kumokeep .
# Published for linux/amd64 and linux/arm64 by .github/workflows/docker.yml.

# The web app and the Go binary build on the build machine's platform and
# cross-compile; only the last stage runs on the target platform.
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/web/build/ ./internal/web/dist/
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /kumokeep ./cmd/kumokeep

# The server is a static binary; the image adds the programs it runs for
# photos: vipsthumbnail (libvips, with HEIC/AVIF via libheif) and ffmpeg for
# video posters. Without them, photos still work with fewer formats.
FROM alpine:3.22
RUN apk add --no-cache vips-tools vips-heif ffmpeg ca-certificates tzdata \
    && adduser -D -H -u 65532 nonroot \
    && mkdir /data && chown 65532:65532 /data && chmod 700 /data
COPY --from=server /kumokeep /usr/local/bin/kumokeep
USER 65532:65532
ENV KUMOKEEP_ADDR=0.0.0.0:8080 \
    KUMOKEEP_DATA_DIR=/data \
    KUMOKEEP_TRUST_PROXY=true
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=1m --start-interval=2s CMD ["kumokeep", "health"]
ENTRYPOINT ["kumokeep"]
CMD ["serve"]

LABEL org.opencontainers.image.title="KumoKeep" \
      org.opencontainers.image.description="A small cloud for the things you keep: files, notes, photos and a password vault." \
      org.opencontainers.image.source="https://github.com/andrei-soimu/KumoKeep" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
