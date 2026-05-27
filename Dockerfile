# syntax=docker/dockerfile:1.7

FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY main.go version.json ./
COPY templates ./templates
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/file_share .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/file_share /app/file_share
EXPOSE 8080 8081
ENV ADMIN_ADDR=:8080 \
    PUBLIC_ADDR=:8081 \
    DB_PATH=/data/file_share.db
ENTRYPOINT ["/app/file_share"]
