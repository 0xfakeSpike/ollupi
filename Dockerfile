# syntax=docker/dockerfile:1
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath -ldflags="-s -w" -o /out/ollupi ./cmd/ollupi

FROM debian:bookworm-slim
LABEL org.opencontainers.image.source="https://github.com/0xfakeSpike/ollupi"
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 ollupi \
    && useradd --uid 10001 --gid 10001 --create-home ollupi \
    && install -d -o ollupi -g ollupi -m 0700 /var/lib/ollupi
COPY --from=build /out/ollupi /usr/local/bin/ollupi
ENV HOME=/home/ollupi OLLUPI_HOME=/var/lib/ollupi
WORKDIR /var/lib/ollupi
USER 10001:10001
EXPOSE 7777
VOLUME ["/var/lib/ollupi"]
ENTRYPOINT ["/usr/local/bin/ollupi"]
CMD ["serve", "--listen", "0.0.0.0:7777", "--allow-origin", "ollupi"]
