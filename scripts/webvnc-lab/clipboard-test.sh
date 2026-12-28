#!/usr/bin/env bash
# Only the synthetic X display. Do not access the host clipboard.
set -eu
name=ferryvnc-web-lab-kasm
test "$(docker inspect -f '{{ index .Config.Labels "ferryvnc.lab" }}' "$name")" = webvnc
docker exec -i "$name" bash -s <<'SHELL'
set -eu
printf 'start' | xclip -selection clipboard
for i in {1..100}; do
    value=$(timeout 1 xclip -selection clipboard -out 2>/dev/null || true)
    if [[ $value == $'FerryVNC 测试\n中文' ]]; then
        sleep 0.6
        printf '回传 FerryVNC\n二' | xclip -selection clipboard
        echo "Received test text and set response."
        exit 0
    fi
    sleep .2
done
echo "No matching clipboard data on test display." >&2
exit 1
SHELL
