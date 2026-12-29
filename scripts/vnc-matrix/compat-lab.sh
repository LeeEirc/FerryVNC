#!/usr/bin/env bash
# Run in a fresh private copy of scripts/vnc-matrix on a Linux Docker host.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
servers=(krfb x0vncserver wayvnc wayvnc-rsa)
if [[ $(stat -c %a .) != 700 || $(stat -c %u .) != "$UID" ]]; then
    echo 'Use a private copy owned by you (mode 700).' >&2
    exit 2
fi
case ${1:-} in
    init)
        mkdir lab
        openssl rand -hex 4 >lab/password
        openssl genrsa -traditional -out lab/wayvnc.key 2048
        openssl rsa -in lab/wayvnc.key -pubout -outform DER -out wayvnc.der
        openssl req -newkey rsa:2048 -nodes -x509 -days 7 -subj '/CN=FerryVNC matrix CA' \
            -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
            -keyout ca.key -out lab-ca.pem 2>/dev/null
        openssl req -newkey rsa:2048 -nodes -subj '/CN=localhost' \
            -keyout lab/server.key -out server.csr 2>/dev/null
        openssl x509 -req -days 7 -in server.csr -CA lab-ca.pem -CAkey ca.key -set_serial 1 \
            -extfile <(printf '%s\n' 'subjectAltName=IP:127.0.0.1,DNS:localhost' 'extendedKeyUsage=serverAuth') \
            -out lab/server.pem
        rm ca.key server.csr
        # The unprivileged containers read these through read-only mounts.
        # On the host all access is restricted by the private parent.
        chmod 755 lab
        chmod 444 lab/*
        exit ;;
    start)
        [[ -s lab/password && -s lab/server.key && -s wayvnc.der ]] || { echo 'Run init first.' >&2; exit 2; }
        openssl x509 -checkend 60 -noout -in lab/server.pem
        chmod 644 scene.py compat-server.sh
        docker build -t ferryvnc-compat:desktop - <compat.Dockerfile ;;
    stop) ;;
    *) echo 'Expected init, start or stop' >&2; exit 2 ;;
esac
for server in "${servers[@]}"; do
    name=ferryvnc-compat-$server
    if [[ $1 == stop ]]; then
        if [[ $(docker inspect -f '{{index .Config.Labels "ferryvnc.compat"}}' "$name" 2>/dev/null) == "$PWD" ]]; then
            docker rm -f "$name"
        fi
        continue
    fi
    out=$PWD/run/$server
    if docker inspect "$name" >/dev/null 2>&1; then
        echo "$name already exists. Stop the previous lab first." >&2
        exit 1
    fi
    mkdir -p "$out"
    chmod 733 "$out"
    rm -f "$out/vnc.sock" "$out/scene.sock" "$out/tlsvnc.sock" "$out/version"
    docker run -d --init --name "$name" --label "ferryvnc.compat=$PWD" \
        --network none --cap-drop ALL --security-opt no-new-privileges \
        --memory 640m --pids-limit 128 --log-opt max-size=2m --log-opt max-file=2 \
        -v "$PWD/lab:/lab:ro" -v "$out:/out" \
        -v "$PWD/scene.py:/matrix/scene.py:ro" -v "$PWD/compat-server.sh:/matrix/server.sh:ro" \
        ferryvnc-compat:desktop bash /matrix/server.sh "$server"
    for _ in {1..100}; do
        if [[ -S $out/vnc.sock && -S $out/scene.sock ]]; then
            echo "$server ready"
            continue 2
        fi
        [[ $(docker inspect -f '{{.State.Running}}' "$name") == true ]] || break
        sleep .2
    done
    docker logs "$name" >&2 || true
    echo "$server failed to start" >&2
    exit 1
done
