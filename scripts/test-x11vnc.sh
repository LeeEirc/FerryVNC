#!/bin/sh
# Run as an unprivileged user on a disposable Linux test host.
set -eu
if [ "$(id -u)" = 0 ]; then
    echo "Use an unprivileged test account" >&2
    exit 1
fi
if [ "${1:-}" != --xvfb ]; then
    exec xvfb-run -a -s "-screen 0 ${FERRY_SCREEN:-1920x1080}x24 -nolisten tcp" "$0" --xvfb
fi
umask 077
tmp=$(mktemp -d)
cleanup() {
    if [ -n "${server:-}" ]; then kill "$server" 2>/dev/null || true; fi
    if [ -n "${terminal:-}" ]; then kill "$terminal" 2>/dev/null || true; fi
    if [ -n "${scroll:-}" ]; then kill "$scroll" 2>/dev/null || true; fi
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
mkdir "$tmp/files"
openssl rand -hex 4 >"$tmp/client"
export FERRY_UI_ECHO_LOG="$tmp/echo"
# The client and terminal share a clock. Keep terminal echo enabled and
# timestamp each received 'z' independently of the next framebuffer scan.
xterm -title FerryVNCEcho -geometry 90x24+0+0 -e sh -c '
    stty -icanon min 1 time 0
    while key=$(dd bs=1 count=1 2>/dev/null); do
        [ -n "$key" ] || break
        if [ "$key" = z ]; then date +%s%N >>"$FERRY_UI_ECHO_LOG"; fi
    done' &
terminal=$!
timeout 10s xdotool search --sync --onlyvisible --name '^FerryVNCEcho$' windowfocus
start_x11vnc() {
    : >"$tmp/log"
    x11vnc -norc -display "$DISPLAY" -localhost -no6 -noipv6 -rfbportv6 -1 \
        -autoport 5909 -forever -shared \
        -ultrafilexfer "$@" >"$tmp/log" 2>&1 &
    server=$!
    for unused in $(seq 1 100); do
        port=$(sed -n 's/^PORT=\([0-9][0-9]*\)$/\1/p' "$tmp/log" | head -1)
        [ -z "$port" ] || break
        sleep .1
    done
    if [ -z "$port" ] || ! kill -0 "$server"; then
        echo "x11vnc did not start" >&2
        exit 1
    fi
    export FERRY_TEST_ADDR="127.0.0.1:$port"
}
start_x11vnc -passwdfile "$tmp/client"
export FERRY_TEST_REMOTE_DIR="$tmp/files"
export FERRY_TEST_PASSWORD_FILE="$tmp/client" FERRY_TEST_REQUIRED=1 FERRY_TEST_SHARED=1
export FERRY_TEST_ECHO=1 FERRY_TEST_LARGE=${FERRY_TEST_LARGE:-1}
if [ "${FERRY_UI_LARGE:-0}" = 1 ]; then
    go test -tags=nsgotest -c -o "$tmp/viewer.test" ./internal/ui/desktop
    # Scroll below the echo area. The native viewer uses a second display.
    xterm -geometry 140x45+580+412 -e sh -c '
        i=0
        while :; do
            i=$((i+1))
            printf "FerryVNC  %06d  scrolling desktop  %s\n" "$i" "$(date +%s%N)"
            sleep .075
        done' &
    scroll=$!
    timeout 10s xdotool search --sync --onlyvisible --name '^FerryVNCEcho$' windowfocus
    export FERRY_UI_ADDR="$FERRY_TEST_ADDR" FERRY_UI_DIR="$tmp/files"
    # NSGo resolves its screenshot directory relative to HOME.
    export HOME="$tmp" NSGO_TEST_TARGET=linux NSGO_TEST_SCREENSHOT_DIR=screens
    xvfb-run -a dbus-run-session -- /usr/bin/time -f 'elapsed=%e cpu=%P rss_kib=%M' \
        "$tmp/viewer.test" -test.run '^TestX11VNCDesktop$' -test.v -test.timeout 5m
    sha256sum "$tmp"/files/*
    exit 0
fi
go test -count=1 -timeout 5m -v ./internal/session -run '^TestX11VNCRoundTrip$'
mkdir "$tmp/ui"
FERRY_UI_ADDR="$FERRY_TEST_ADDR" FERRY_UI_DIR="$tmp/ui" \
    go test -count=1 -timeout 1m -v ./internal/ui/desktop -run '^TestX11VNCDesktop$'

# Exercise the same desktop over native VeNCrypt. x11vnc now advertises
# RFB 3.8 instead of 3.6, even though -ultrafilexfer is still present.
kill "$server"
wait "$server" || true
server=
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
    -addext 'subjectAltName=IP:127.0.0.1' -keyout "$tmp/key" -out "$tmp/cert" 2>/dev/null
cat "$tmp/key" "$tmp/cert" >"$tmp/server.pem"
start_x11vnc -passwdfile "$tmp/client" -ssl "$tmp/server.pem" -vencrypt force -anontls never
FERRY_TEST_X11VNC_TLS="$tmp" \
    go test -count=1 -timeout 2m -v ./internal/session -run '^TestX11VNCNativeTLS$'

# Change only the login on the same loopback-only test display.
kill "$server"
wait "$server" || true
server=
start_x11vnc -nopw -ssl "$tmp/server.pem" -vencrypt force -anontls never
FERRY_TEST_X11VNC_TLS="$tmp" FERRY_TEST_X11VNC_NOPW=1 \
    go test -count=1 -timeout 2m -v ./internal/session -run '^TestX11VNCNativeTLS$'
