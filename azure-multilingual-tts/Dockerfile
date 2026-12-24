ARG BUILD_ARCH=amd64
ARG BUILD_FROM=ghcr.io/home-assistant/${BUILD_ARCH}-base

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

ARG BUILD_ARCH
ARG BUILD_VERSION=dev

WORKDIR /src

COPY go.mod ./
COPY cmd/ cmd/
COPY internal/ internal/
RUN case "$BUILD_ARCH" in \
      amd64) goarch=amd64 ;; \
      aarch64) goarch=arm64 ;; \
      *) echo "Unsupported architecture: $BUILD_ARCH" >&2; exit 1 ;; \
    esac && \
    CGO_ENABLED=0 GOARCH="$goarch" GOOS=linux \
      go build -trimpath -ldflags="-s -w -X main.version=${BUILD_VERSION}" \
      -o /out/azure-multilingual-tts ./cmd/azure-multilingual-tts

FROM $BUILD_FROM

RUN apk add --no-cache ca-certificates

COPY --from=builder /out/azure-multilingual-tts /usr/bin/azure-multilingual-tts

# s6-overlay clears the container environment; restore SUPERVISOR_TOKEN for discovery.
CMD [ "/usr/bin/with-contenv", "/usr/bin/azure-multilingual-tts" ]

LABEL io.hass.type="addon"
