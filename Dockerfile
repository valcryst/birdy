# syntax=docker/dockerfile:1

# ── build ────────────────────────────────────────────────────────────────
# Both base images are pinned by digest so a build is reproducible and a moved
# tag cannot change what ships; Dependabot (docker ecosystem) bumps the digests.
FROM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
WORKDIR /src

# Cache modules first.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=0.1.0-dev
# CGO stays off — modernc.org/sqlite is pure Go, so the binary is static and
# needs nothing from the final image to run.
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/floreabogdan/birdy/internal/buildinfo.Version=${VERSION}" \
      -o /out/birdy ./cmd/birdy

# ── runtime ──────────────────────────────────────────────────────────────
# bird3 from the CZ.NIC Labs repository, pinned to the 3.3.x line: the "bird -p"
# parser in this image has to accept the config the daemon on the host runs, and
# birdy's --bird-mode=3 rejects the 3.4 branch.
FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e
# ca-certificates: outbound TLS (PeeringDB, SMTP over TLS).
# bird3: the "bird -p" parser birdy uses to syntax-check a candidate config.
#       This is NOT the running daemon — that stays on the host and is reached
#       over the mounted control socket.
#
# The birdy account keeps uid 101 / gid 102, the ids every image up to 0.7.0
# used, so an existing birdy-data volume stays owned by it across the upgrade.
# The state directory holds BGP session passwords in the clear, so it is
# birdy's alone (0750).
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates wget \
 && wget -O /usr/share/keyrings/cznic-labs-pkg.gpg https://pkg.labs.nic.cz/gpg \
 && echo "deb [signed-by=/usr/share/keyrings/cznic-labs-pkg.gpg] https://pkg.labs.nic.cz/bird3 bookworm main" \
      > /etc/apt/sources.list.d/cznic-labs-bird3.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends "bird3=3.3.4-cznic.1~bookworm" \
 && apt-get purge -y wget \
 && apt-get autoremove -y \
 && rm -rf /var/lib/apt/lists/* \
 && addgroup --system --gid 102 birdy \
 && adduser --system --uid 101 --gid 102 --home /var/lib/birdy --no-create-home \
      --shell /usr/sbin/nologin birdy \
 && install -d -o birdy -g birdy -m 0750 /var/lib/birdy

COPY --from=build /out/birdy /usr/local/bin/birdy

VOLUME /var/lib/birdy
EXPOSE 8080
USER birdy
ENTRYPOINT ["birdy"]
# Inside a container birdy must listen on all interfaces so a published port can
# reach it; control the exposure by choosing what you publish it to (see
# docker-compose.yml) and by setting the IP allow-list once you log in. Add
# --read-only here to run it as a pure viewer.
CMD ["server", "--listen", "0.0.0.0:8080"]
