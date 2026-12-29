FROM ubuntu:26.04 AS desktop
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        tigervnc-scraping-server tigervnc-tools krfb dbus-x11 qt6-qpa-plugins \
        sway wayvnc wl-clipboard xwayland xvfb x11-xserver-utils xfonts-base \
        socat python3 python3-tk \
    && rm -rf /var/lib/apt/lists/* && install -d -m 1777 /tmp/.X11-unix
USER ubuntu
WORKDIR /home/ubuntu
