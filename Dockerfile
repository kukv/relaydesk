# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# 1. SPA ビルド(出力先は /src/server/web/dist)
FROM node:26.15.0-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 2. Go ビルド(SPA を embed する)
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/server/web/dist ./web/dist
# リリースはタグの版を渡す(既定のサンドボックスのイメージのタグになる)。空なら latest を使う。
ARG VERSION=""
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/kukv/relaydesk/server/internal/config.version=${VERSION}" \
    -o /out/relaydesk ./cmd/relaydesk

# 3. 実行イメージ
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=server /out/relaydesk /relaydesk
EXPOSE 8090
ENTRYPOINT ["/relaydesk"]
