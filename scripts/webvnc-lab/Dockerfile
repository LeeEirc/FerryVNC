FROM ubuntu:24.04 AS base
ARG UBUNTU_MIRROR
RUN if [ -n "$UBUNTU_MIRROR" ]; then \
      sed -i "s|http://.*.ubuntu.com/ubuntu/|$UBUNTU_MIRROR/|g" /etc/apt/sources.list.d/ubuntu.sources; \
    fi && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        x11-xserver-utils xfonts-base xterm xdotool xclip
WORKDIR /home/ubuntu
ENV DISPLAY=:1
ENTRYPOINT ["bash", "/start.sh"]

FROM base AS ws
RUN DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        tigervnc-standalone-server tigervnc-tools websockify
COPY start.sh /start.sh
USER ubuntu

FROM base AS kasm
COPY kasm.deb /tmp/kasm.deb
RUN DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends /tmp/kasm.deb
COPY start.sh /start.sh
USER ubuntu

# KasmVNC 1.5.2 opens the unversioned FFmpeg library names at runtime.
# Keep the ordinary kasm target free of video libraries to test fallback.
FROM kasm AS h264
USER root
RUN DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        libavformat-dev libavcodec-dev libswscale-dev libavutil-dev && apt-get clean
USER ubuntu

# Build the upstream synthetic desktop without changing its encoder.
FROM base AS libvnc-build
RUN DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        cmake gcc make pkg-config libc6-dev zlib1g-dev libjpeg-dev \
        libavformat-dev libavcodec-dev libswscale-dev libavutil-dev
COPY libvncserver.tar.gz /tmp/
WORKDIR /src
RUN tar xzf /tmp/libvncserver.tar.gz --strip-components=1 && \
    printf '\nadd_executable(zippy examples/server/zippy.c)\ntarget_link_libraries(zippy vncserver)\n' >>CMakeLists.txt && \
    cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
        -DWITH_LIBVNCCLIENT=OFF -DWITH_TESTS=OFF -DWITH_EXAMPLES=OFF -DWITH_WEBSOCKETS=OFF && \
    grep -qE '^#define LIBVNCSERVER_HAVE_LIBAVCODEC +1' build/include/rfb/rfbconfig.h && \
    cmake --build build -j2 --target zippy

FROM ws AS rfb-h264
USER root
RUN DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        libavcodec60 libswscale7 libjpeg-turbo8 && apt-get clean
COPY --from=libvnc-build /src/build/zippy /usr/local/bin/
USER ubuntu
