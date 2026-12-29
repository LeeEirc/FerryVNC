#!/usr/bin/env bash
set -euo pipefail
umask 077
case ${1:?} in
    ws|rfb-h264)
        tigervncpasswd -f </lab/password >rfbauth
        if [[ $1 == rfb-h264 ]]; then
            port=5900
            zippy -width 1280 -height 720 -rfbport "$port" -rfbauth "$HOME/rfbauth" &
        else
            port=5901
            Xtigervnc "$DISPLAY" -geometry 1024x768 -depth 24 -localhost -nolisten tcp \
                -SecurityTypes VncAuth -PasswordFile "$HOME/rfbauth" -noreset &
        fi
        websockify 8080 "127.0.0.1:$port" &
        websockify --ssl-only --cert /lab/server.pem --key /lab/server.key 8443 "127.0.0.1:$port" &
        ;;
    kasm|h264)
        mkdir -p "$HOME/.vnc"
        cat /lab/password /lab/password | kasmvncpasswd -u ferry -w -r
        cat >"$HOME/.vnc/kasmvnc.yaml" <<'CONFIG'
network:
  websocket_port: 8443
  use_ipv6: false
  ssl:
    pem_certificate: /lab/server.pem
    pem_key: /lab/server.key
CONFIG
        if [[ $1 == h264 ]]; then
            cat >>"$HOME/.vnc/kasmvnc.yaml" <<'CONFIG'
encoding:
  video_streaming_mode:
    codec: h264
CONFIG
        fi
        # The official launcher supplies the browser-compatible RFB configuration.
        kasmvncserver "$DISPLAY" -nolisten tcp -noreset -prompt 0 -noxstartup
        tail -F "$HOME"/.vnc/*.log &
        ;;
    *) exit 2 ;;
esac
if [[ $1 != rfb-h264 ]]; then
    for _ in {1..100}; do
        if xset q >/dev/null 2>&1; then break; fi
        sleep .1
    done
    xsetroot -solid '#265b81'
    xterm -title FerryVNC -geometry 88x32+32+32 -e cat &
    timeout 5s xdotool search --onlyvisible --sync --name '^FerryVNC$' windowfocus
fi
for _ in {1..100}; do
    if grep -qE ':20FB .* 0A ' /proc/net/tcp{,6} && \
        { [[ -z ${port:-} ]] || grep -qE ':1F90 .* 0A ' /proc/net/tcp{,6}; } && \
        { [[ $1 != rfb-h264 ]] || grep -qE ':170C .* 0A ' /proc/net/tcp{,6}; }; then
        touch ready
        wait -n
        exit
    fi
    sleep .1
done
echo 'WebSocket listener did not appear.' >&2
exit 1
