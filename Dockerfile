# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM node:24-alpine AS assets
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/input.css frontend/build.mjs frontend/ui.js frontend/fonts.css ./
COPY web /src/web
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
COPY testdata ./testdata
COPY --from=assets /src/web/dist ./web/dist
RUN go vet ./... && go test ./...
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags='-s -w' -o /out/yt-playlist-sync .

FROM denoland/deno:bin AS deno

FROM python:3.13-slim
# tzdata-legacy: old zone names such as Asia/Saigon, common in existing setups
RUN apt-get update && \
    apt-get install -y --no-install-recommends ffmpeg gosu tini tzdata-legacy && \
    rm -rf /var/lib/apt/lists/*
# yt-dlp needs a JavaScript runtime to get past YouTube's challenges
COPY --from=deno /deno /usr/local/bin/deno
# change YTDLP_REFRESH to install the newest yt-dlp instead of a cached layer
ARG YTDLP_REFRESH=0
RUN echo "$YTDLP_REFRESH" && \
    pip install --no-cache-dir --upgrade 'yt-dlp[default,curl-cffi]' 'bgutil-ytdlp-pot-provider==2.0.2'
COPY --from=build /out/yt-playlist-sync /usr/local/bin/yt-playlist-sync
COPY tools/tag.py /app/tag.py
COPY --chmod=755 entrypoint.sh /app/entrypoint.sh
ENV DENO_DIR=/data/cache/deno DENO_NO_UPDATE_CHECK=1 HOME=/data PYTHONDONTWRITEBYTECODE=1
EXPOSE 8080
VOLUME ["/data", "/downloads"]
HEALTHCHECK --interval=30s --timeout=10s --start-period=20s CMD ["yt-playlist-sync", "healthcheck"]
ENTRYPOINT ["tini", "--", "/app/entrypoint.sh"]
