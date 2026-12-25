# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# エージェントがコードを変える作業場所(run ごとの Pod)の既定のイメージ。
# GitHub からリポジトリを取るだけの取得用のコンテナにも使う(読み取りのトークンはこちらにだけ渡る)。
# relaydesk が前提にするもの: GNU coreutils の timeout(時間切れで 124)・sh・git 2.32 以上(読み取りのトークンを
# GIT_CONFIG_COUNT で渡し、GIT_CONFIG_GLOBAL で利用者の設定を外す)・util-linux の flock・ca-certificates・uid 1000 の利用者と
# 書き込める HOME・uid 1000 が書き込める /workspace・sleep infinity。
FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e

ARG TARGETARCH
# Go と Node.js は公式の tarball を sha256 で確かめて入れる(値は go.dev/dl と nodejs.org/dist の SHASUMS256.txt)。
ARG GO_VERSION=1.27.5
ARG GO_SHA256_AMD64=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
ARG GO_SHA256_ARM64=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb
ARG NODE_VERSION=26.15.1
ARG NODE_SHA256_AMD64=382e7f8a496c242fcfa2063d23d7904cb5b0629a6cb059e26548f047511e41ae
ARG NODE_SHA256_ARM64=47740c479c839dec174bfffccda8207540211c4d33031759fa168472f2fa6420

RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential ca-certificates curl git make xz-utils \
 && rm -rf /var/lib/apt/lists/*

RUN set -eu; \
    case "${TARGETARCH}" in \
      amd64) go_sha="${GO_SHA256_AMD64}"; node_arch=x64; node_sha="${NODE_SHA256_AMD64}" ;; \
      arm64) go_sha="${GO_SHA256_ARM64}"; node_arch=arm64; node_sha="${NODE_SHA256_ARM64}" ;; \
      *) echo "unsupported arch: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSLo /tmp/go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    echo "${go_sha}  /tmp/go.tar.gz" | sha256sum -c -; \
    tar -C /usr/local -xzf /tmp/go.tar.gz; \
    curl -fsSLo /tmp/node.tar.xz "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-${node_arch}.tar.xz"; \
    echo "${node_sha}  /tmp/node.tar.xz" | sha256sum -c -; \
    mkdir -p /usr/local/node; \
    tar -C /usr/local/node --strip-components=1 -xJf /tmp/node.tar.xz; \
    rm /tmp/go.tar.gz /tmp/node.tar.xz

# Go のモジュールとビルドのキャッシュは HOME の下(GOPATH の既定)に置く。エージェントが書ける /home/agent/go/bin は、
# git などのシステムのコマンドを差し替えられないよう PATH の最後に置く。
ENV PATH=/usr/local/go/bin:/usr/local/node/bin:$PATH:/home/agent/go/bin

RUN useradd --create-home --uid 1000 --user-group --shell /bin/bash agent \
 && mkdir /workspace \
 && chown 1000:1000 /workspace

USER 1000:1000
ENV HOME=/home/agent
WORKDIR /workspace
CMD ["sleep", "infinity"]
