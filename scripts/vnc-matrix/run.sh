#!/usr/bin/env bash
# One non-root, network-isolated container per server. Never use host DISPLAY.
set -euo pipefail
if [[ ! -x /matrix/matrix.test || $HOME != /home/ubuntu ]]; then
    echo 'Use scripts/test-vnc-matrix.sh to run in an isolated container' >&2
    exit 2
fi
umask 077
export FERRY_MATRIX_SERVER=$1 FERRY_MATRIX_ADDR=127.0.0.1:5901
export DISPLAY=:1 FERRY_MATRIX_SCENE=1
log=$HOME/server.log
trap 'if [[ $? != 0 ]]; then cat "$log" >&2; fi' EXIT
start() {
    "$@" >>"$log" 2>&1 &
    server=$!
}
ready() {
    for _ in {1..100}; do
        if ! kill -0 "$server" 2>/dev/null; then return 1; fi
        if "$@" >/dev/null 2>&1; then return; fi
        sleep .1
    done
    echo "Timed out starting $1" >&2
    return 1
}
if [[ $1 = tigervnc || $1 = tightvnc || $1 = x11vnc || $1 = turbovnc ]]; then
    export FERRY_MATRIX_PASSWORD_FILE=$HOME/client
    head -c4 /dev/urandom | od -An -tx1 | tr -d ' ' >client
    tigervncpasswd -f <client >rfbauth
fi
case $1 in
    tigervnc)
        package=tigervnc-standalone-server
        start Xtigervnc "$DISPLAY" -geometry 1280x720 -depth 24 -localhost -nolisten tcp \
            -SecurityTypes VncAuth -PasswordFile "$HOME/rfbauth" -noreset ;;
    tightvnc)
        package=tightvncserver
        start Xtightvnc "$DISPLAY" -geometry 1280x720 -depth 24 -localhost -nolisten tcp \
            -rfbauth "$HOME/rfbauth" ;;
    turbovnc)
        FERRY_MATRIX_VERSION=$(/opt/TurboVNC/bin/Xvnc -version 2>&1 | sed -n '1s/.* v\([^ ]*\).*/\1/p')
        start /opt/TurboVNC/bin/Xvnc "$DISPLAY" -geometry 640x720+0+0,640x720+640+0 -depth 24 -localhost -nolisten tcp \
            -securitytypes VNC -rfbauth "$HOME/rfbauth" -noreset ;;
    x11vnc)
        package=x11vnc
        start Xvfb "$DISPLAY" -screen 0 1280x720x24 -nolisten tcp -noreset
        ready xset q
        start x11vnc -display "$DISPLAY" -localhost -rfbport 5901 -forever -shared \
            -passwdfile "$HOME/client" -ultrafilexfer ;;
    wayvnc)
        package=wayvnc
        export XDG_RUNTIME_DIR=$HOME/run WLR_BACKENDS=headless WLR_RENDERER=pixman
        mkdir "$XDG_RUNTIME_DIR"
        cat >sway.conf <<'SWAY'
output * mode 1280x720
xwayland force
exec echo "$DISPLAY $WAYLAND_DISPLAY" > "$HOME/displays"
SWAY
        start sway -c "$HOME/sway.conf"
        ready test -s "$HOME/displays"
        read -r DISPLAY WAYLAND_DISPLAY <"$HOME/displays"
        export WAYLAND_DISPLAY
        start wayvnc 127.0.0.1 5901 ;;
    qemu)
        package=qemu-system-x86
        unset FERRY_MATRIX_SCENE
        start qemu-system-x86_64 -name FerryVNC -machine pc,accel=tcg -nodefaults -device VGA \
            -S -display none -vnc 127.0.0.1:1 ;;
    *) exit 2 ;;
esac
if [[ -n ${package:-} ]]; then
    FERRY_MATRIX_VERSION=$(dpkg-query -W -f='${Version}' "$package")
fi
export FERRY_MATRIX_VERSION
# Inspect the isolated container's listen table without a second RFB connection.
ready grep -qE ':170D .* 0A ' /proc/net/tcp
/matrix/matrix.test -test.run '^TestVNCServerMatrix$' -test.v -test.timeout=150s

# Keep the mixed-auth check separate from the VncAuth performance samples.
if [[ $1 = tigervnc ]]; then
    export DISPLAY=:2
    start Xtigervnc "$DISPLAY" -geometry 1280x720 -depth 24 -nolisten tcp -noreset \
        -rfbport -1 -rfbunixpath "$HOME/tlsvnc.sock" \
        -SecurityTypes TLSVnc,VncAuth -PasswordFile "$HOME/rfbauth"
    ready test -S "$HOME/tlsvnc.sock"
    ready xset q
    FERRY_MATRIX_TLS_PROBE=1 /matrix/matrix.test -test.run '^TestTigerVNCMixedTLS$' -test.v -test.timeout=40s
fi
