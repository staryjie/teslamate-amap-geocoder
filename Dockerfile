# syntax=docker/dockerfile:1

ARG GO_VERSION=1.26

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev

# 国内构建：走 goproxy.cn，避免 proxy.golang.org 超时。
# GOSUMDB 用国内镜像；不要关闭校验。
ENV GOPROXY=https://goproxy.cn,direct \
    GOSUMDB=sum.golang.google.cn

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/geocode ./cmd/geocode

FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app
COPY --from=build /out/geocode /usr/local/bin/geocode

USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/geocode"]
CMD ["watch"]
