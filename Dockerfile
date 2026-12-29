FROM alpine:latest
LABEL maintainer="aetaric@gmail.com"
COPY checkrr /checkrr
RUN apk add --no-cache ffmpeg tzdata

ARG TARGETARCH
RUN DRIVERS="mesa-va-gallium mesa-vulkan-ati" \
 && case "${TARGETARCH}" in \
        amd64) DRIVERS="${DRIVERS} intel-media-driver mesa-vulkan-intel libva-intel-driver" ;; \
        arm64) DRIVERS="${DRIVERS} mesa-vulkan-intel" ;; \
    esac \
 && apk add --no-cache ${DRIVERS}

# checkrr operates in strictly read-only mode by default.
# Mount media libraries read-only (e.g. -v /path/to/media:/media:ro).
WORKDIR "/"
ENTRYPOINT [ "/checkrr" ]
