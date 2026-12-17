# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

ARG TARGETOS=linux
ARG TARGETARCH=amd64

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/truenas-zfs-unlocker ./cmd/truenas-zfs-unlocker

FROM gcr.io/distroless/static:nonroot

ENV TZ="UTC"

COPY --from=builder --chown=nonroot:nonroot /out/truenas-zfs-unlocker /truenas-zfs-unlocker

USER nonroot:nonroot

ENTRYPOINT ["/truenas-zfs-unlocker"]
