ARG GO_VERSION=1.27.3
FROM golang:${GO_VERSION}-alpine AS build
RUN apk add --no-cache build-base
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags="-s -w" -o /forum ./cmd && CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags="-s -w" -o /forum-manage ./cmd/manage

FROM alpine:3.23
RUN apk add --no-cache ca-certificates && addgroup -g 10001 forum && adduser -D -u 10001 -G forum forum
WORKDIR /app
COPY --from=build /forum /app/forum
COPY --from=build /forum-manage /app/forum-manage
COPY static /app/static
VOLUME ["/data", "/app/uploads"]
RUN mkdir -p /data /app/uploads /app/.local && chown -R forum:forum /data /app/uploads /app/.local
USER forum
# HTTPS with a self-signed certificate on https://localhost:4000 by default.
# For a public server set TLS_CERT_FILE/TLS_KEY_FILE (or use compose.yaml).
ENV FORUM_ADDR=0.0.0.0:4000 FORUM_DB_PATH=/data/forum.db FORUM_BACKUP_DIR=/data/backups \
    FORUM_SELF_SIGNED=1 PUBLIC_BASE_URL=https://localhost:4000
EXPOSE 4000
# Docker marks the container unhealthy when the server stops answering or
# cannot read its database; the forum binary performs the check itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/app/forum", "healthcheck"]
CMD ["/app/forum"]
