FROM ubuntu:26.04 AS turbo-amd64
ADD --checksum=sha256:652b11403946dd16782d107247845579954d179567c9a66397f3afb568cf1d5a https://github.com/TurboVNC/turbovnc/releases/download/3.3.3/turbovnc_3.3.3_amd64.deb /turbo.deb
FROM ubuntu:26.04 AS turbo-arm64
ADD --checksum=sha256:71a91aa1107ac5f1f02f91443b1cab0f5a16f39fb5dd86ab924ae7903f58006e https://github.com/TurboVNC/turbovnc/releases/download/3.3.3/turbovnc_3.3.3_arm64.deb /turbo.deb
FROM turbo-${TARGETARCH} AS turbo
RUN dpkg-deb -x /turbo.deb /

FROM ubuntu:26.04 AS base
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        tigervnc-standalone-server tigervnc-tools tightvncserver x11vnc \
        x11-xserver-utils xfonts-base xvfb libturbojpeg0 python3-tk xwayland \
        sway swaybg wayvnc qemu-system-x86 seabios \
    && rm -rf /var/lib/apt/lists/*
USER ubuntu
WORKDIR /home/ubuntu

FROM base AS full
COPY --from=turbo /opt/TurboVNC /opt/TurboVNC
