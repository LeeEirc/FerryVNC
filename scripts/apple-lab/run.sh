#!/usr/bin/env bash
# Use a separate local Swipt checkout. Neither the server nor its dependencies
# are compiled into FerryVNC. No screen capture or real accounts are involved.
set -euo pipefail
umask 077
swipt=$(cd "${1:?provide the path to a Swipt checkout}" && pwd)
test -d "$swipt/internal/rfb/media"
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
adapter="$tmp/swipt"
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
    rm -rf "$tmp"
}
trap finish EXIT
# Keep all generated files and test adaptations out of the original checkout.
mkdir -p "$adapter/internal"
cp "$swipt"/go.{mod,sum} scripts/apple-lab/peer.go "$adapter/"
cp -RL "$swipt"/internal/{bgra,outbox,rfb} "$adapter/internal/"
if [[ ${FERRY_LAB_DUAL:-} == 1 ]]; then
    # Swipt currently advertises one screen and ignores display requests.
    # Reuse its authenticated reader and framebuffer writer. Validate the
    # first protected request before answering the queued SetEncodings.
    python3 - "$adapter/internal/rfb" <<'PY'
from pathlib import Path
import sys

def replace(file, old, new):
    path = Path(sys.argv[1]) / file
    text = path.read_text()
    if text.count(old) != 1:
        sys.exit(f"Swipt {file} changed, check the dual-display adapter")
    path.write_text(text.replace(old, new))

replace("server_messages.go", "ServerFlagControlPrivilege | 1<<5", "ServerFlagControlPrivilege | 2<<5")
session = "server_session.go"
replace(session, "type ServerSession struct {", "type ServerSession struct {\n\tlabLayout []byte")
replace(session, "return held, nil", """
    request, err := readClientMessage(s.stream)
    if err == nil {
        peer := s.server.handler.(interface { DualLayout([]byte, []byte) ([]byte, error) })
        s.labLayout, err = peer.DualLayout(request, displayLayoutRectangle(s.screen, 1).payload)
        s.screen.Width *= 2
        s.framebuffer[0] = s.screen.Width
    }
    return held, err""")
replace(session, "displayLayoutRectangle(screen, s.viewerScale)",
        "newRectangle(0, 0, 0, 0, EncodingDisplayLayout, s.labLayout)")
PY
fi
(cd "$adapter" && go build -o "$tmp/peer" peer.go)
viewer=${FERRY_LAB_VIEWER:-}
if [[ ${FERRY_LAB_UI:-} != 1 ]]; then
    if [[ -z "$viewer" ]]; then
        mkdir -p "$tmp/Contents/MacOS"
        if [[ -n "${FERRY_LAB_FRAMEWORKS:-}" ]]; then
            mkdir "$tmp/Contents/Frameworks"
            cp "$FERRY_LAB_FRAMEWORKS"/*.dylib "$tmp/Contents/Frameworks/"
        fi
        viewer="$tmp/Contents/MacOS/viewer"
        go test -c -o "$viewer" ./internal/session
    elif [[ "$viewer" != /* || ! -f "$viewer" || ! -x "$viewer" ]]; then
        echo "FERRY_LAB_VIEWER must be an absolute path to an executable test binary or wrapper" >&2
        exit 1
    fi
fi
clip=internal/h264/testdata/red-yuv444p.hevc
modes=(audio video timeout)
if [[ ${FERRY_LAB_DUAL:-} == 1 ]]; then
    modes=(dual)
    clip="$tmp/dual.hevc"
    ffmpeg -v error -f lavfi -i 'color=red:size=256x64,format=yuv444p,drawbox=x=128:y=0:w=128:h=64:color=blue:t=fill' \
        -frames:v 1 -c:v libx265 -x265-params 'pools=1:keyint=1:repeat-headers=1:info=0:log-level=error' \
        -f hevc "$clip"
elif [[ ${FERRY_LAB_UI:-} == 1 ]]; then
    modes=(audio)
elif [[ ${FERRY_LAB_RECOVERY:-} == 1 ]]; then
    modes=(clipboard resize resize-timeout resize-no-frame)
    export FERRY_LAB_RESIZED="$tmp/resize.hevc"
    ffmpeg -v error -f lavfi -i 'color=blue:size=96x64,format=yuv444p' \
        -frames:v 1 -c:v libx265 -x265-params 'pools=1:keyint=1:repeat-headers=1:info=0:log-level=error' \
        -f hevc "$FERRY_LAB_RESIZED"
elif [[ ${FERRY_LAB_IMPAIRED:-} == 1 ]];then
    modes=(impaired)
elif [[ ${FERRY_LAB_LOSS:-} == 1 || ${FERRY_LAB_MOTION:-} == 1 ]]; then
    if [[ ${FERRY_LAB_LOSS:-} == 1 ]]; then
        modes=(loss)
        pattern='color=red:size=128x64:rate=30'
        keyint=300
    else
        modes=(motion)
        # A central patch changes colour every half second over a moving pattern.
        pattern="testsrc2=size=1920x1080:rate=30,drawbox=880:460:160:160:red:t=fill,drawbox=880:460:160:160:blue:t=fill:enable='gte(mod(n,30),15)'"
        keyint=30
    fi
    clip="$tmp/${modes[0]}.hevc"
    ffmpeg -v error -f lavfi -i "$pattern" -frames:v 60 \
        -pix_fmt yuv444p -c:v libx265 -tune zerolatency -preset ultrafast \
        -x265-params "aud=1:keyint=$keyint:repeat-headers=1:pools=4:frame-threads=1:info=0:log-level=error" \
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
        go tool nsgo test -target macos -count=1 -run '^TestAppleSessionWindowLab$' ./internal/ui/desktop || {
            tail -n 20 "$tmp/$mode.log"
            exit 1
        }
    elif ! "$viewer" -test.timeout 60s -test.v -test.run '^TestAppleScreenSharingLab$'; then
        tail -n 20 "$tmp/$mode.log"
        exit 1
    fi
    if [[ "$mode" == timeout ]]; then
        grep -F 'Standard 3.8 type 30 pixel' "$tmp/$mode.log"
    else
        grep -F 'Input rfb.ViewerKey' "$tmp/$mode.log"
        grep -F 'Input rfb.ViewerPointer' "$tmp/$mode.log"
        if [[ "$mode" == clipboard ]]; then
            grep -F 'Input rfb.ViewerClipboard' "$tmp/$mode.log"
        elif [[ "$mode" == loss ]]; then
            grep -F 'Keyframe request 3' "$tmp/$mode.log"
        elif [[ "$mode" == resize* ]]; then
            grep -F 'Reconfiguring media' "$tmp/$mode.log"
        fi
        if [[ "$mode" == dual ]]; then
            grep -F 'Validated encrypted 0x1d displays=2 each=128x64' "$tmp/$mode.log"
            if [[ ${FERRY_LAB_UI:-} == 1 ]]; then
                grep -F 'Right display click' "$tmp/$mode.log"
            else
                grep -F 'Right display pointer x=192 y=32' "$tmp/$mode.log"
            fi
        fi
    fi
    cleanup
done
