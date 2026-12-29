#!/usr/bin/env bash
# Build only the session test executable. No source or host display in Docker.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# = 0 ]]; then
    set -- tigervnc tightvnc x11vnc wayvnc qemu turbovnc ultravnc tightvnc-windows apple realvnc krfb x0vncserver wayvnc-auth
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
target=base
for server in "$@"; do
    if [[ $server = turbovnc ]]; then target=full; fi
done
image=ferryvnc-matrix:$target
failed=0
for server in "$@"; do
    case $server in
        tigervnc|tightvnc|x11vnc|wayvnc|qemu|turbovnc)
            if [[ ! -f $tmp/matrix.test ]]; then
                docker build --target "$target" -t "$image" - <scripts/vnc-matrix/Dockerfile
                arch=$(docker image inspect --format '{{.Architecture}}' "$image")
                GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$tmp/matrix.test" ./internal/session
                cp scripts/vnc-matrix/{run.sh,scene.py} "$tmp/"
                chmod 755 "$tmp" "$tmp/matrix.test"
                chmod 644 "$tmp/run.sh" "$tmp/scene.py"
            fi
            echo "=== $server"
            docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges \
                -v "$tmp:/matrix:ro" -e FERRY_MATRIX_SAMPLES -e FERRY_MATRIX_MAX_P95 \
                "$image" bash /matrix/run.sh "$server" || failed=1
            ;;
        ultravnc|tightvnc-windows|apple|realvnc|krfb|x0vncserver|wayvnc-auth)
            prefix=FERRY_MATRIX_$(echo "$server" | tr 'a-z-' 'A-Z_')
            addr=${prefix}_ADDR user=${prefix}_USER pw=${prefix}_PASSWORD_FILE auth=${prefix}_AUTH ca=${prefix}_CA_FILE
            if [[ -z ${!addr:-} ]]; then
                echo "SKIP $server ($addr not configured)"
                continue
            fi
            echo "=== $server"
            FERRY_MATRIX_SERVER="$server" FERRY_MATRIX_ADDR="${!addr}" FERRY_MATRIX_SCENE=0 \
                FERRY_MATRIX_CA_FILE="${!ca:-}" \
                FERRY_MATRIX_USER="${!user:-}" FERRY_MATRIX_PASSWORD_FILE="${!pw:-}" FERRY_MATRIX_AUTH="${!auth:-}" \
                go test -count=1 -v -run '^TestVNCServerMatrix$' ./internal/session || failed=1
            ;;
        *) echo "Unknown server: $server" >&2; exit 2 ;;
    esac
done
exit "$failed"
