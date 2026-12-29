#!/usr/bin/env bash
# Compile on the Docker host and draw only on the synthetic KasmVNC display.
set -euo pipefail
cd "$(dirname "$0")"
case ${2:-kasm} in
    kasm|h264) name="ferryvnc-web-lab-${2:-kasm}" ;;
    *) echo 'Expected kasm or h264 as the target' >&2; exit 2 ;;
esac
test "$(docker inspect -f '{{ index .Config.Labels "ferryvnc.lab" }}' "$name")" = webvnc
case ${1:-on} in
    on)
        tmp=$(mktemp -d)
        trap 'rm -f "$tmp/ferry-pattern"; rmdir "$tmp"' EXIT
        cc -O2 -Wall pattern.c -o "$tmp/ferry-pattern" -lX11
        chmod 755 "$tmp/ferry-pattern"
        docker cp "$tmp/ferry-pattern" "$name:/tmp/ferry-pattern"
        docker exec -d "$name" /tmp/ferry-pattern
        docker exec "$name" timeout 5s xdotool search --onlyvisible --sync \
            --name '^FerryVNC-WebP-Pattern$' getwindowgeometry
        ;;
    off) docker exec "$name" pkill -TERM -x ferry-pattern || [[ $? == 1 ]] ;;
    *) echo 'Expected on or off' >&2; exit 2 ;;
esac
