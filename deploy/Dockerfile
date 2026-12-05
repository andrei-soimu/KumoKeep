# Build from the repository root: docker build -f deploy/Dockerfile -t kumokeep .

FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/web/build/ ./internal/web/dist/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /kumokeep ./cmd/kumokeep

# The server is a static binary; the image adds the programs it runs for
# photos: vipsthumbnail (libvips, with HEIC/AVIF via libheif) and ffmpeg for
# video posters. Without them, photos still work with fewer formats.
FROM alpine:3.22
RUN apk add --no-cache vips-tools vips-heif ffmpeg ca-certificates \
    && adduser -D -H -u 65532 nonroot
COPY --from=server /kumokeep /kumokeep
USER 65532:65532
ENV KUMOKEEP_ADDR=0.0.0.0:8080 \
    KUMOKEEP_DATA_DIR=/data \
    KUMOKEEP_TRUST_PROXY=true
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/kumokeep"]
CMD ["serve"]
