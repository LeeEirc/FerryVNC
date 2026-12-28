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
