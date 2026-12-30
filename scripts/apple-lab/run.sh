#!/usr/bin/env bash
# Use a separate local Swipt checkout. Neither the server nor its dependencies
# are compiled into FerryVNC. No screen capture or real accounts are involved.
set -euo pipefail
umask 077
swipt=$(cd "${1:?provide the path to a Swipt checkout}" && pwd)
test -d "$swipt/internal/rfb/media"
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
adapter=
pid=
cleanup() {
    if [[ -n "$pid" ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
        pid=
    fi
}
finish() {
    cleanup
    if [[ -n "$adapter" ]]; then
        rm -f "$adapter/peer.go"
        rmdir "$adapter"
    fi
    rm -rf "$tmp"
}
trap finish EXIT
adapter=$(mktemp -d "$swipt/ferry-lab.XXXXXXXX")
cp scripts/apple-lab/peer.go "$adapter/peer.go"
(cd "$adapter" && go build -o "$tmp/peer" peer.go)
mkdir -p "$tmp/Contents/MacOS"
if [[ -n "${FERRY_LAB_FRAMEWORKS:-}" ]]; then
    mkdir "$tmp/Contents/Frameworks"
    cp "$FERRY_LAB_FRAMEWORKS"/*.dylib "$tmp/Contents/Frameworks/"
fi
go test -c -o "$tmp/Contents/MacOS/viewer" ./internal/session
clip=internal/h264/testdata/red-yuv444p.hevc
modes=(audio video timeout)
if [[ ${FERRY_LAB_UI:-} == 1 ]]; then
    modes=(audio)
elif [[ ${FERRY_LAB_MOTION:-} == 1 ]]; then
    modes=(motion)
    clip="$tmp/motion.hevc"
    # A central patch changes colour every half second over a moving pattern.
    ffmpeg -v error -f lavfi -i 'testsrc2=size=1920x1080:rate=30' -frames:v 60 \
        -vf "drawbox=880:460:160:160:red:t=fill,drawbox=880:460:160:160:blue:t=fill:enable='gte(mod(n,30),15)'" \
        -pix_fmt yuv444p -c:v libx265 -tune zerolatency -preset ultrafast \
        -x265-params 'aud=1:keyint=30:repeat-headers=1:pools=4:frame-threads=1:info=0:log-level=error' \
        -f hevc "$clip"
fi
for mode in "${modes[@]}"; do
    FERRY_LAB_PASSWORD=$(openssl rand -hex 16)
    export FERRY_LAB_MODE="$mode" FERRY_LAB_PASSWORD
    echo "Testing $mode"
    "$tmp/peer" "$clip" >"$tmp/$mode.addr" 2>"$tmp/$mode.log" &
    pid=$!
    for i in {1..100}; do
        if [[ -s "$tmp/$mode.addr" ]]; then break; fi
        sleep 0.05
    done
    if [[ ! -s "$tmp/$mode.addr" ]]; then cat "$tmp/$mode.log"; exit 1; fi
    export FERRY_LAB_ADDR="$(cat "$tmp/$mode.addr")"
    if [[ ${FERRY_LAB_UI:-} == 1 ]]; then
        go tool nsgo test -target macos -count=1 -run '^TestAppleSessionWindowLab$' ./internal/ui/desktop
    elif ! "$tmp/Contents/MacOS/viewer" -test.timeout 60s -test.v -test.run '^TestAppleScreenSharingLab$'; then
        tail -n 20 "$tmp/$mode.log"
        exit 1
    fi
    if [[ "$mode" == timeout ]]; then
        grep -F 'Standard 3.8 type 30 pixel' "$tmp/$mode.log"
    else
        grep -F 'Input rfb.ViewerKey' "$tmp/$mode.log"
        grep -F 'Input rfb.ViewerPointer' "$tmp/$mode.log"
    fi
    cleanup
done
