# SPDX-License-Identifier: AGPL-3.0-or-later
# Cosmo Mail multi-stage Docker image (Vue 3 frontend + Go single binary)

# ── Stage 1: Build Frontend ───────────────────────────────────────────────────
FROM node:22-alpine AS frontend-builder

WORKDIR /src/web
RUN corepack enable

COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile

COPY web/ ./
RUN pnpm build

# ── Stage 2: Build Go Backend (with embedded frontend) ────────────────────────
FROM golang:1.25-alpine AS backend-builder

ARG APP_VERSION=""
ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src/server

COPY server/go.mod server/go.sum ./
RUN go mod download

COPY version.json /src/version.json
COPY server/ ./
COPY --from=frontend-builder /src/server/dist ./embedfs/dist

RUN VERSION="${APP_VERSION}" \
    && if [ -z "${VERSION}" ]; then \
         VERSION="$(sed -n 's/.*"latest"[[:space:]]*:[[:space:]]*"v\{0,1\}\([^"]*\)".*/\1/p' /src/version.json | head -n 1)"; \
       fi \
    && VERSION="${VERSION:-dev}" \
    && CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
       go build -trimpath \
         -ldflags="-s -w -X cosmomail/buildinfo.Version=${VERSION} -X main.isProduction=true" \
         -o /out/cosmomail .

# ── Stage 3: Minimal Runtime ──────────────────────────────────────────────────
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget \
    && mkdir -p /app /data

WORKDIR /app

COPY --from=backend-builder /out/cosmomail /app/cosmomail

ENV TZ=Asia/Shanghai \
    COSMOMAIL_ENV=production \
    COSMOMAIL_HOST=0.0.0.0 \
    COSMOMAIL_PORT=8080 \
    COSMOMAIL_DSN=/data/cosmomail.db \
    COSMOMAIL_POLL_INTERVAL=180 \
    COSMOMAIL_IDLE_REFRESH=600

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD wget -qO- "http://127.0.0.1:${COSMOMAIL_PORT}/health" >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/cosmomail"]
