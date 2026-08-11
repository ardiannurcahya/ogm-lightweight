FROM golang:1.26-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 \
    GOOS=${TARGETOS:-linux} \
    GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w" -o /out/ogm-lw ./cmd/server

FROM alpine:3.22

RUN apk add --no-cache ca-certificates \
    && addgroup -S memory \
    && adduser -S -G memory -h /home/memory memory \
    && mkdir -p /data \
    && chown memory:memory /data

COPY --from=build --chown=memory:memory /out/ogm-lw /usr/local/bin/ogm-lw
COPY --chmod=755 docker/healthcheck.sh /usr/local/bin/healthcheck
RUN ln -s /usr/local/bin/ogm-lw /usr/local/bin/ogm-lightweight

USER memory:memory
ENV MEMORY_SERVER_ADDRESS=0.0.0.0:8080 \
    MEMORY_DATABASE_PATH=/data/memory.db

VOLUME ["/data"]
EXPOSE 8080
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
    CMD ["/usr/local/bin/healthcheck"]

ENTRYPOINT ["/usr/local/bin/ogm-lw"]
