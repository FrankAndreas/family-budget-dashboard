# Stage 1: build the binary (cgo, against libvips)
FROM golang:1.27.5-trixie AS build

RUN apt-get update \
    && apt-get install -y --no-install-recommends libvips-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /family-budget ./cmd/family-budget

# Stage 2: runtime image with only the libvips runtime libraries, Poppler's tools (PDF receipts) and the binary
FROM debian:trixie-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends libvips42t64 poppler-utils ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Non-root user (999:999) and the database folder mounted as a volume.
# Compose can run the container as another user instead (PUID/PGID, see README_DOCKER.md).
RUN groupadd -r -g 999 appgroup && useradd -r -u 999 -g appgroup appuser && \
    mkdir -p /app/data && chown appuser:appgroup /app/data

COPY --from=build /family-budget /usr/local/bin/family-budget

WORKDIR /app
# glibc's malloc: at most two arenas (instead of eight per core), so freed C memory (libvips) isn't kept in many
ENV MALLOC_ARENA_MAX=2
# libvips opens a file by what it holds, not by its name: an SVG or a PDF named .jpg would reach librsvg or poppler.
# This refuses every loader that isn't meant for untrusted files (JPEG, PNG, HEIC and the like stay).
ENV VIPS_BLOCK_UNTRUSTED=1
USER appuser

EXPOSE 8000

# No HEALTHCHECK here: compose decides ("family-budget healthcheck" answers it)
ENTRYPOINT ["family-budget"]
CMD ["serve"]
