#!/usr/bin/env bash
set -euo pipefail
umask 077
case ${1:?} in
    ws)
        tigervncpasswd -f </lab/password >rfbauth
        Xtigervnc "$DISPLAY" -geometry 1024x768 -depth 24 -localhost -nolisten tcp \
            -SecurityTypes VncAuth -PasswordFile "$HOME/rfbauth" -noreset &
        websockify 8080 127.0.0.1:5901 &
        websockify --ssl-only --cert /lab/server.pem --key /lab/server.key 8443 127.0.0.1:5901 &
        ;;
    kasm)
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
        # The official launcher supplies the browser-compatible RFB configuration.
        kasmvncserver "$DISPLAY" -nolisten tcp -noreset -prompt 0 -noxstartup
        tail -F "$HOME"/.vnc/*.log &
        ;;
    *) exit 2 ;;
esac
for _ in {1..100}; do
    if xset q >/dev/null 2>&1; then break; fi
    sleep .1
done
xsetroot -solid '#265b81'
xterm -title FerryVNC -geometry 88x32+32+32 -e cat &
timeout 5s xdotool search --onlyvisible --sync --name '^FerryVNC$' windowfocus
for _ in {1..100}; do
    if grep -qE ':20FB .* 0A ' /proc/net/tcp{,6} && \
        { [[ $1 != ws ]] || grep -qE ':1F90 .* 0A ' /proc/net/tcp{,6}; }; then
        touch ready
        wait -n
        exit
    fi
    sleep .1
done
echo 'WebSocket listener did not appear.' >&2
exit 1
