ARG ARCH
ARG VALKEY_IMAGE=valkey/valkey:8.1.10@sha256:3fbd2e3e4b6e85e046c1e7c215e8f79087bc0357789184305806664e320996f3

# The SRS core is an *image* input, not a source tree: a fork only has to publish an image with the
# same layout (/usr/local/srs/objs/srs plus its conf dir). It must be declared here, in the global
# scope, because it is used in a FROM; a stage-local ARG is invisible to FROM and makes BuildKit
# fail with an empty base name. The release path never overrides it. The contract a fork must
# satisfy is exercised by scripts/tools/srs-contract.sh.
ARG SRS_IMAGE=ossrs/srs:7
ARG SRS_SOURCE=upstream

# Carry a private runtime so the focal system libraries remain unchanged.
FROM ${VALKEY_IMAGE} AS valkey-runtime
COPY scripts/tools/prepare-valkey-runtime.sh /prepare-valkey-runtime.sh
RUN sh /prepare-valkey-runtime.sh
COPY scripts/tools/valkey-COPYING /runtime/licenses/Valkey-COPYING

FROM ${ARCH}ossrs/oryx:focal-1 AS valkey-base
COPY --from=valkey-runtime /runtime /opt/oryx/valkey
COPY scripts/tools/valkey-wrapper.sh /usr/local/bin/redis-server
COPY scripts/tools/valkey-wrapper.sh /usr/local/bin/redis-cli
COPY scripts/tools/valkey-wrapper.sh /usr/local/bin/valkey-server
COPY scripts/tools/valkey-wrapper.sh /usr/local/bin/valkey-cli
RUN chmod 755 /usr/local/bin/redis-server /usr/local/bin/redis-cli /usr/local/bin/valkey-server /usr/local/bin/valkey-cli && \
    redis-server --version && redis-cli --version && valkey-server --version && valkey-cli --version

FROM ${ARCH}node:22 AS node

# Keeping the core an image means there is no conditional COPY, the release path is untouched (CI
# never passes SRS_IMAGE), and swapping it is one flag plus a rollback flag.
FROM ${SRS_IMAGE} AS srs

RUN mv /usr/local/srs/objs/ffmpeg/bin/ffmpeg /usr/local/bin/ffmpeg && \
    ln -sf /usr/local/bin/ffmpeg /usr/local/srs/objs/ffmpeg/bin/ffmpeg

RUN rm -rf /usr/local/srs/objs/nginx/html/console \
    /usr/local/srs/objs/nginx/html/players

FROM ${ARCH}ossrs/srs:ubuntu20 AS build

ARG BUILDPLATFORM
ARG TARGETPLATFORM
ARG TARGETARCH
RUN echo "BUILDPLATFORM: $BUILDPLATFORM, TARGETPLATFORM: $TARGETPLATFORM, TARGETARCH: $TARGETARCH"

# For ui build.
COPY --from=node /usr/local/bin /usr/local/bin
COPY --from=node /usr/local/lib /usr/local/lib
# For SRS server, always use the latest release version.
COPY --from=srs /usr/local/srs /usr/local/srs

ADD releases /g/releases
ADD mgmt /g/mgmt
ADD platform /g/platform
ADD ui /g/ui
ADD usr /g/usr
ADD test /g/test
ADD Makefile /g/Makefile

# For node to use more memory to fix: JavaScript heap out of memory
ENV NODE_OPTIONS="--max-old-space-size=4096"

# The UI is always built from the source in the build context (make build includes
# make -C ui), never from a pre-built ui/build: a cached or stale pre-built bundle
# would silently ship an outdated UI. BuildKit caches this RUN step by its inputs,
# so repeat builds with an unchanged ui/ are a cache hit and stay fast.
WORKDIR /g
RUN export SRS_NO_LINT=1 && \
    make clean && make -j build && make install

# UPX compression (--best --lzma) of the srs/platform binaries was removed:
# UPX-LZMA self-extraction crashes intermittently at process startup on
# GitHub Actions runner kernels (zero output, non-zero exit), which took down
# the CI integration test ("Start SRS failed"). See docs/local-test.md#FAQ.

# For youtube-dl, see https://github.com/ytdl-org/ytdl-nightly
# Use bookworm to avoid stale bullseye-security Release metadata breaking apt.
FROM ${ARCH}python:3.9-slim-bookworm AS ytdl

RUN apt-get update -y && apt-get install -y binutils curl unzip && \
    pip install pyinstaller

WORKDIR /g
RUN curl -O -L https://github.com/ytdl-org/youtube-dl/archive/refs/heads/master.zip && \
    unzip -q master.zip && cd youtube-dl-master && \
    pyinstaller --onefile --clean --noconfirm --name youtube-dl youtube_dl/__main__.py && \
    cp dist/youtube-dl /usr/local/bin/ && \
    ldd /usr/local/bin/youtube-dl

# Full-featured ffmpeg+ffprobe from BtbN GPL builds, with hardware
# encoders (nvenc/qsv/vaapi/amf) compiled in. Arch selected by TARGETARCH.
# https://github.com/BtbN/FFmpeg-Builds/releases
FROM debian:bookworm-slim AS ffmpeg-full
ARG TARGETARCH
RUN apt-get update -y && apt-get install -y --no-install-recommends curl xz-utils ca-certificates && \
    case "${TARGETARCH}" in \
      amd64) FFB=ffmpeg-master-latest-linux64-gpl.tar.xz ;; \
      arm64) FFB=ffmpeg-master-latest-linuxarm64-gpl.tar.xz ;; \
      *) echo "unsupported arch ${TARGETARCH}" && exit 1 ;; \
    esac && \
    curl -fsSL "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/${FFB}" \
      | tar -xJ --strip-components=2 -C /usr/local/bin \
        "$(echo ${FFB} | sed 's/[.]tar[.]xz//')/bin/ffmpeg" \
        "$(echo ${FFB} | sed 's/[.]tar[.]xz//')/bin/ffprobe" && \
    chmod +x /usr/local/bin/ffmpeg /usr/local/bin/ffprobe

# A minimal zmqsend (ZMQ PUB sender) for FFmpeg's zmq filter, built on focal so its glibc
# matches the runtime image. See scripts/tools/zmqsend.c.
FROM ${ARCH}ubuntu:focal AS zmqsend
RUN apt-get update -y && apt-get install -y --no-install-recommends gcc libzmq3-dev && \
    rm -rf /var/lib/apt/lists/*
COPY scripts/tools/zmqsend.c /zmqsend.c
RUN gcc -O2 -o /usr/local/bin/zmqsend /zmqsend.c -lzmq && ldd /usr/local/bin/zmqsend

# http://releases.ubuntu.com/focal/
#FROM ${ARCH}ubuntu:focal AS dist
FROM valkey-base AS dist

# The base image ships no tzdata and no /etc/localtime, so TZ=Asia/Taipei was silently ignored and
# every log line, `date`, and the slate clock ran on UTC. Install the database so the environment
# variable means what it says.
RUN apt-get update -y && apt-get install -y --no-install-recommends tzdata && \
    rm -rf /var/lib/apt/lists/*

# Expose ports @see https://github.com/ossrs/oryx/blob/main/DEVELOPER.md#docker-allocated-ports
EXPOSE 2022 2443 1935 8080 5060 9000 8000/udp 10080/udp

# Record which SRS core this image carries. The value cannot be an ENV from the srs stage (ARG
# scope), so the platform reads the running SRS version at query time; this label pins the build
# input for `docker inspect` and for the deploy tooling.
ARG SRS_IMAGE
ARG SRS_SOURCE
# The git revision is stamped into every page's asset URLs (?v=<revision>), so a build always gets
# fresh css/js while unchanged assets keep their long cache. Without it the token would not move on
# a local rebuild and browsers would serve a stale player.css.
ARG ORYX_REVISION=dev
# release = tagged CI build, local = local-deploy.ps1, dev = anything else. The product version is a
# source constant, so the channel plus revision is what tells two builds of v5.22.16 apart.
ARG ORYX_CHANNEL=dev
LABEL org.opencontainers.image.srs.image="${SRS_IMAGE}"
LABEL org.opencontainers.image.srs.source="${SRS_SOURCE}"
LABEL org.opencontainers.image.revision="${ORYX_REVISION}"
LABEL org.opencontainers.image.channel="${ORYX_CHANNEL}"
ENV ORYX_REVISION="${ORYX_REVISION}"
ENV ORYX_CHANNEL="${ORYX_CHANNEL}"
# A plain `docker build .` has no git revision, and every such build would otherwise share the token
# "dev" and keep serving cached assets. Record a build-unique value the platform falls back to. The
# build time is written in the SAME layer, so a rebuild always refreshes it instead of keeping the
# timestamp of the first cached layer.
RUN if [ -n "${ORYX_REVISION}" ] && [ "${ORYX_REVISION}" != "dev" ]; then \
      echo "${ORYX_REVISION}" > /etc/oryx-revision; \
    else \
      echo "dev-$(date +%s)" > /etc/oryx-revision; \
    fi; \
    date -u +%Y-%m-%dT%H:%M:%SZ > /etc/oryx-built-at
# Runtime visibility: the platform reports these next to its own version, so a screenshot or a log
# says which core produced it.
ENV ORYX_SRS_IMAGE="${SRS_IMAGE}"
ENV ORYX_SRS_SOURCE="${SRS_SOURCE}"

# Copy files from build.
COPY --from=build /usr/local/oryx /usr/local/oryx
COPY --from=build /usr/local/srs /usr/local/srs
COPY --from=ytdl /usr/local/bin/youtube-dl /usr/local/bin/

# Swap in full-featured ffmpeg/ffprobe; keep the previous fit-build as a
# fallback binary so it can be restored by swapping filenames if ever needed.
RUN mv /usr/local/bin/ffmpeg /usr/local/bin/ffmpeg-fit && \
    mv /usr/local/bin/ffprobe /usr/local/bin/ffprobe-fit || true
    COPY --from=ffmpeg-full /usr/local/bin/ffmpeg /usr/local/bin/ffmpeg
    COPY --from=ffmpeg-full /usr/local/bin/ffprobe /usr/local/bin/ffprobe
# Runtime libraries for hardware encoding:
# - VAAPI/QSV: libva/libdrm client libs, libva-drm DRM backend, mesa/intel userspace drivers.
# - NVENC: NOT baked in. libnvidia-encode must match the host driver's nvenc API
#   version, so we rely on the nvidia-container-toolkit runtime to mount the host
#   driver's libraries (native Linux), or the user mounts them manually (WSL2,
#   where the runtime doesn't auto-mount them). A baked version (e.g. 570) goes
#   stale as the host driver updates and breaks the nvenc API handshake.
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update -y && apt-get install -y --no-install-recommends \
    libva2 libva-drm2 libdrm2 libx11-6 \
    mesa-va-drivers intel-media-va-driver libzmq5 && rm -rf /var/lib/apt/lists/*

# The ZMQ PUB sender used to switch the program composite's picture at runtime.
COPY --from=zmqsend /usr/local/bin/zmqsend /usr/local/bin/zmqsend

# Prepare data directory.
RUN mkdir -p /data && \
    cd /usr/local/oryx/platform/containers && \
    rm -rf data && ln -sf /data .

# Ensure platform/objs exists for SRS pid file. The repo ships it as a Git
# symlink to containers/objs; on Windows the checkout degrades and BuildKit
# turns junctions into dangling absolute-path symlinks, so rebuild it here.
RUN cd /usr/local/oryx/platform && \
    mkdir -p containers/objs && \
    rm -rf objs && \
    ln -s containers/objs objs

CMD ["./bootstrap"]
