#!/usr/bin/env bash
# Test from a Mac/Linux workstation against an isolated compat-lab.sh host.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# != 2 || $1 == -* || ! $2 =~ ^/tmp/ferryvnc-compat\.[a-zA-Z0-9]+$ ]]; then
    echo "Usage: $0 ssh-host /tmp/ferryvnc-compat.XXXXXXXX" >&2
    exit 2
fi
host=$1
remote=$2
umask 077
lab=$(mktemp -d /tmp/ferryvnc-client.XXXXXXXX)
cleanup() {
    if [[ -S $lab/ssh ]]; then
        ssh -S "$lab/ssh" -O exit "$host" >/dev/null 2>&1 || true
    fi
    rm -rf "$lab"
}
trap cleanup EXIT
servers=(krfb x0vncserver wayvnc wayvnc-rsa)
forwards=(-L "$lab/tlsvnc.sock:$remote/run/x0vncserver/tlsvnc.sock")
port=19590
for name in "${servers[@]}"; do
    port=$((port + 1))
    forwards+=(-L "127.0.0.1:$port:$remote/run/$name/vnc.sock"
               -L "$lab/$name.sock:$remote/run/$name/scene.sock")
done
ssh -fMN -S "$lab/ssh" -o BatchMode=yes -o ExitOnForwardFailure=yes "${forwards[@]}" "$host"
copy() {
    scp -q -o "ControlPath=$lab/ssh" -o BatchMode=yes "$host:$remote/$1" "$lab/$2"
}
copy lab/password password
copy lab-ca.pem lab-ca.pem
copy wayvnc.der wayvnc.der
for name in "${servers[@]}"; do
    copy "run/$name/version" "$name.version"
done
export FERRY_COMPAT_LAB=$lab
go test -count=1 -v -run '^TestVNCCompatDesktop$' ./internal/session
if [[ ${FERRY_COMPAT_NATIVE:-} == macos ]]; then
    go tool nsgo test -target macos -env "FERRY_COMPAT_LAB=$lab" -count=1 -v \
        -run '^TestVNCCompatWindow$' ./internal/ui/desktop
else
    go test -count=1 -v -run '^TestVNCCompatWindow$' ./internal/ui/desktop
fi
