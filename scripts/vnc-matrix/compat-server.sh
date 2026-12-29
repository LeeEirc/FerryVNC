#!/usr/bin/env bash
# The only network in this container is loopback. SSH forwards the two
# sockets in /out from the Docker host's private directory.
set -euo pipefail
[[ $HOME == /home/ubuntu && -s /lab/password && -d /out ]] || exit 2
umask 077
export DISPLAY=:1 LANG=C.UTF-8 XDG_RUNTIME_DIR=$HOME/run
mkdir "$XDG_RUNTIME_DIR"
start() {
    "$@" &
    pid=$!
}
ready() {
    for _ in {1..150}; do
        kill -0 "$pid" 2>/dev/null || return 1
        if "$@" >/dev/null 2>&1; then return; fi
        sleep .1
    done
    echo "Timed out starting $1" >&2
    return 1
}
if [[ $1 != wayvnc* ]]; then
    start Xvfb "$DISPLAY" -screen 0 1280x720x24 -nolisten tcp -noreset
    ready xset q
fi
case $1 in
    krfb)
        package=krfb
        mkdir -p .config
        # Write only the newly generated lab password, in the config
        # format used by Krfb's noWallet setting (KStringHandler::obscure).
        python3 - <<'PY'
from pathlib import Path
password = Path("/lab/password").read_text().strip()
assert len(password) == 8 and all(c in "0123456789abcdef" for c in password)
Path(".config/krfbrc").write_text("""[TCP]
useDefaultPort=false
port=5901
listenIPv6=false
publishService=false
[Security]
noWallet=true
allowUnattendedAccess=true
unattendedPassword=""" + "".join(chr(0x1001f - ord(c)) for c in password) + "\n")
PY
        export QT_QPA_PLATFORM=xcb XDG_SESSION_TYPE=x11
        start dbus-run-session -- krfb --nodialog ;;
    x0vncserver)
        package=tigervnc-scraping-server
        tigervncpasswd -f </lab/password >rfbauth
        # Also exercise the package defaults (TLSVnc,VncAuth) over a
        # private socket, independently of the certificate-based endpoint.
        start X0tigervnc -display "$DISPLAY" -rfbport -1 -rfbunixpath /out/tlsvnc.sock \
            -rfbunixmode 0666 -PasswordFile "$HOME/rfbauth"
        ready test -S /out/tlsvnc.sock
        start X0tigervnc -display "$DISPLAY" -localhost -rfbport 5901 -AlwaysShared \
            -SecurityTypes X509Vnc,VncAuth -PasswordFile "$HOME/rfbauth" \
            -X509Cert /lab/server.pem -X509Key /lab/server.key ;;
    wayvnc|wayvnc-rsa)
        package=wayvnc
        export WLR_BACKENDS=headless WLR_RENDERER=pixman XWAYLAND_NO_GLAMOR=1
        cat >sway.conf <<'SWAY'
output * mode 1280x720
xwayland force
exec echo "$DISPLAY $WAYLAND_DISPLAY $SWAYSOCK" > "$HOME/displays"
SWAY
        start sway -c "$HOME/sway.conf"
        ready test -s "$HOME/displays"
        read -r DISPLAY WAYLAND_DISPLAY SWAYSOCK <"$HOME/displays"
        export WAYLAND_DISPLAY SWAYSOCK
        cat >wayvnc.conf <<EOF
enable_auth=true
username=ferry
password=$(cat /lab/password)
EOF
        if [[ $1 == wayvnc-rsa ]]; then
            echo 'rsa_private_key_file=/lab/wayvnc.key' >>wayvnc.conf
        else
            printf '%s\n' 'private_key_file=/lab/server.key' 'certificate_file=/lab/server.pem' >>wayvnc.conf
        fi
        start wayvnc --transient-seat -C "$HOME/wayvnc.conf" 127.0.0.1 5901 ;;
    *) exit 2 ;;
esac
ready grep -qE ':170D .* 0A ' /proc/net/tcp
dpkg-query -W -f='${Version}\n' "$package" >/out/version
chmod 644 /out/version
# One fresh pattern or interactive probe per forwarded scene connection.
socat UNIX-LISTEN:/out/scene.sock,mode=0666,fork EXEC:'python3 /matrix/scene.py' &
socat UNIX-LISTEN:/out/vnc.sock,mode=0666,fork TCP:127.0.0.1:5901 &
wait -n
