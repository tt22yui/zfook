# syntax=docker/dockerfile:1

# 1. 前端构建（Vite + Vditor 静态资源本地化）
# 固定在构建机平台（$BUILDPLATFORM）上跑：多架构构建时不需要在 QEMU 里再跑一遍 node，
# 产出的都是静态文件，跟目标架构无关。
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /w
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 1b. OneNote 解析组件（one2html CLI，纯 Rust）
# 不固定 --platform：交给 buildx 按目标架构构建（arm64 走 QEMU），产物是 musl 静态链接，可直接进 alpine。
# 稳定版工具链必须关掉默认的 backtrace 特性（它用到 nightly 的 #![feature]），onepkg 负责解析 .onepkg。
FROM rust:1-alpine AS onebuild
RUN apk add --no-cache musl-dev gcc
RUN cargo install --locked --no-default-features --features bin,onepkg \
    one2html --version 2.0.1 --root /out

# 2. 后端编译（把前端产物 embed 进单二进制）
# 同样在构建机平台上编译，用 TARGETOS/TARGETARCH 交叉编译出目标架构的二进制。
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /w/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /zfook .

# 3. 运行层
FROM alpine:3.20
RUN apk add --no-cache tzdata ca-certificates
# VERSION 由 CI 用 --build-arg 传入（值等于仓库里的版本号）。
# 这里必须写 LABEL：发布流水线里「按架构导 docker load 用的 tar」那次构建不经过
# metadata-action，不写在这里 tar 包 load 进来后 docker inspect 查不到版本号。
ARG VERSION=dev
LABEL org.opencontainers.image.title="zfook" \
      org.opencontainers.image.description="泽波笔记 · 纯 Markdown 落盘的极简自托管笔记" \
      org.opencontainers.image.version="${VERSION}"
ENV TZ=Asia/Shanghai \
    ZFOOK_ADDR=:8080 \
    ZFOOK_DATA=/data
COPY --from=build /zfook /usr/local/bin/zfook
COPY --from=onebuild /out/bin/one2html /usr/local/bin/one2html
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["zfook"]
