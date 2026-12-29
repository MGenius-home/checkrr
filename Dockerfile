FROM --platform=$BUILDPLATFORM node:22-alpine AS ui-builder
WORKDIR /src/webserver
COPY webserver/package*.json ./
RUN npm ci --no-audit --no-fund
COPY webserver/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:alpine AS go-builder
ENV GOTOOLCHAIN=auto
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui-builder /src/webserver/build ./webserver/build

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
RUN CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build -tags "osusergo netgo" \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE} -X main.builtBy=docker" \
    -o /out/checkrr .

FROM alpine:latest
LABEL maintainer="aetaric@gmail.com"
COPY --from=go-builder /out/checkrr /checkrr
RUN apk add --no-cache ffmpeg tzdata

ARG TARGETARCH
RUN DRIVERS="mesa-va-gallium mesa-vulkan-ati" \
 && case "${TARGETARCH}" in \
        amd64) DRIVERS="${DRIVERS} intel-media-driver mesa-vulkan-intel libva-intel-driver" ;; \
        arm64) DRIVERS="${DRIVERS} mesa-vulkan-intel" ;; \
    esac \
 && apk add --no-cache ${DRIVERS}

EXPOSE 8585
# checkrr operates in strictly read-only mode by default.
# Mount media libraries read-only (e.g. -v /path/to/media:/media:ro).
WORKDIR "/"
ENTRYPOINT [ "/checkrr" ]
