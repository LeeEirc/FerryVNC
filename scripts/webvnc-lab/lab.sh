#!/usr/bin/env bash
# Run from a private copy on a Linux Docker host. Never use host X11 or credentials.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
if [[ ${1:-} == init ]]; then
    if [[ $(stat -c %a .) != 700 ]]; then
        echo 'Copy this directory to a private directory (mode 700) before init.' >&2
        exit 2
    fi
    mkdir lab
    openssl rand -base64 6 >lab/password
    openssl req -newkey rsa:2048 -nodes -x509 -days 7 -subj '/CN=FerryVNC lab CA' \
        -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
        -keyout ca.key -out lab-ca.pem 2>/dev/null
    openssl req -newkey rsa:2048 -nodes -subj '/CN=localhost' \
        -keyout lab/server.key -out server.csr 2>/dev/null
    openssl x509 -req -days 7 -in server.csr -CA lab-ca.pem -CAkey ca.key -set_serial 1 \
        -extfile <(printf '%s\n' 'subjectAltName=IP:127.0.0.1,DNS:localhost' 'extendedKeyUsage=serverAuth') \
        -out lab/server.pem
    rm ca.key server.csr
    # The non-root container reads these through a read-only mount.
    # Access on the host is restricted by the private parent directory.
    chmod 755 lab
    chmod 444 lab/*
    exit
fi
target=${1:?Expected init, ws, kasm, h264, rfb-h264 or stop}
case $target in
    ws) ports=(-p 127.0.0.1:18480:8080 -p 127.0.0.1:18443:8443) ;;
    rfb-h264)
        echo 'a7c4c6cb5e6dc3aa293a59e378d9502af0bc580ea8239420b5beb747232af480  libvncserver.tar.gz' | sha256sum -c -
        ports=(-p 127.0.0.1:18446:5900 -p 127.0.0.1:18447:8080 -p 127.0.0.1:18448:8443) ;;
    kasm|h264)
        case $(docker version --format '{{.Server.Arch}}') in
            amd64) hash=89a5d1fbe9e032b122202be158a2b25f15c97e0a5b8dcf92a5e6835c7b7b2acd ;;
            arm64) hash=4d680f3d1eb77fb155ae67af7f9fa25d7fbd38a7f69ae146784c7f738e2eed1a ;;
            *) exit 2 ;;
        esac
        echo "$hash  kasm.deb" | sha256sum -c -
        if [[ $target == h264 ]]; then
            ports=(-p 127.0.0.1:18445:8443)
        else
            ports=(-p 127.0.0.1:18444:8443)
        fi ;;
    stop)
        for name in ferryvnc-web-lab-{ws,kasm,h264,rfb-h264}; do
            if [[ $(docker inspect -f '{{ index .Config.Labels "ferryvnc.lab" }}' "$name" 2>/dev/null) == webvnc ]]; then
                docker stop "$name"
            fi
        done
        exit ;;
    *) exit 2 ;;
esac
[[ -r lab/server.pem && -r lab/server.key && -s lab/password ]] || {
    echo 'Run ./lab.sh init in a fresh private copy first.' >&2
    exit 2
}
image="ferryvnc-web-lab:$target"
docker build --build-arg UBUNTU_MIRROR --target "$target" -t "$image" .
docker run -d --rm --init --name "ferryvnc-web-lab-$target" --label ferryvnc.lab=webvnc \
    --cap-drop=ALL --security-opt=no-new-privileges --memory 768m --pids-limit 128 \
    -v "$PWD/lab:/lab:ro" "${ports[@]}" "$image" "$target"
for _ in {1..25}; do
    if docker exec "ferryvnc-web-lab-$target" test -e /home/ubuntu/ready 2>/dev/null; then
        echo "$target ready"
        exit
    fi
    docker inspect "ferryvnc-web-lab-$target" >/dev/null 2>&1 || break
    sleep 1
done
echo "$target failed to start. Check docker logs ferryvnc-web-lab-$target." >&2
exit 1
