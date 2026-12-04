# syntax=docker/dockerfile:1

# ---- 1. build the React UI -------------------------------------------------
FROM oven/bun:1.3 AS web
WORKDIR /web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

# ---- 2. the Go server --------------------------------------------------------
FROM golang:1.27-alpine AS server
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY server/go.mod server/go.sum ./
# The dependencies (pure-Go SQLite is a big compile: ~800 MB, minutes on the
# NAS) get their own layer, rebuilt only when go.mod changes. -p 1: one
# compile at a time, so the NAS's 2 GB are enough.
RUN go mod download && go build -p 1 modernc.org/sqlite golang.org/x/text/cases golang.org/x/text/unicode/norm
COPY server/ ./
RUN go build -p 1 -ldflags="-s -w" -o /tubegrab ./cmd/tubegrab

# ---- 3. runtime: the Go server; Python + yt-dlp + ffmpeg + bun for its helpers
FROM python:3.12-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends ffmpeg tini \
 && rm -rf /var/lib/apt/lists/*

# yt-dlp needs a JS runtime to solve YouTube's player challenges; reuse bun
COPY --from=web /usr/local/bin/bun /usr/local/bin/bun

WORKDIR /app
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt

# The server is Go; Python runs only as its short-lived helpers: downloads
# (python -m tubegrab.worker) and reorganising by the filing rules
# (python -m tubegrab.tools).
COPY --from=server /tubegrab /usr/local/bin/tubegrab
COPY docker/entrypoint.sh ./
COPY tubegrab ./tubegrab
COPY static ./static
COPY --from=web /web/dist ./web/dist

ENV TUBEGRAB_DOWNLOADS=/downloads \
    TUBEGRAB_BASE=/app \
    TUBEGRAB_PYTHON=/usr/local/bin/python \
    TUBEGRAB_COOKIES=/config/cookies.txt \
    TUBEGRAB_PORT=8765 \
    PUID=1026 \
    PGID=100 \
    YTDLP_AUTOUPDATE=1 \
    HOME=/tmp \
    PYTHONUNBUFFERED=1 \
    MALLOC_ARENA_MAX=2

VOLUME ["/downloads"]
EXPOSE 8765
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s \
  CMD python -c "import urllib.request,os;urllib.request.urlopen(f'http://127.0.0.1:{os.environ[\"TUBEGRAB_PORT\"]}/api/jobs',timeout=4)"

ENTRYPOINT ["tini", "--", "/app/entrypoint.sh"]
