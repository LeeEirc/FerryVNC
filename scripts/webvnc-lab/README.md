# WS、WSS 与 KasmVNC 互通环境

在专用 Linux Docker 主机上执行，需要 Bash、OpenSSL、curl、Docker 和可用的 Ubuntu 软件源。两个容器各有独立的 1024 × 768 虚拟桌面，使用非 root 用户运行。仅向主机回环地址发布 TCP 端口，不共享宿主的显示、剪贴板和文件。请勿用于生产数据。

| 服务 | 测试地址 | 认证 |
| --- | --- | --- |
| websockify 转发 TigerVNC | `ws://127.0.0.1:18480/websockify` | VNC 密码 |
| 同一台 TigerVNC | `wss://127.0.0.1:18443/websockify` | VNC 密码 |
| KasmVNC 1.5.2 | `wss://127.0.0.1:18444/websockify` | HTTP Basic，用户名 `ferry` |

在仓库根目录执行以下命令。若使用远程测试机，先将此目录连同 `.dockerignore` 复制到测试机。保存输出的临时目录名，后面用于获取测试凭据和停止容器。

```bash
lab=$(mktemp -d)
cp -R scripts/webvnc-lab/. "$lab/"
echo "$lab"
cd "$lab"
./lab.sh init
./lab.sh ws
arch=$(docker version --format '{{.Server.Arch}}')
curl -fLsS "https://github.com/kasmtech/KasmVNC/releases/download/v1.5.2/kasmvncserver_ubuntu_noble_1.5.2_${arch}.deb" -o kasm.deb
./lab.sh kasm
```

如需更换 Ubuntu 镜像源，在构建前设置 `UBUNTU_MIRROR`，例如 `http://archive.ubuntu.com/ubuntu`。KasmVNC 支持 amd64 和 arm64 软件包，启动脚本会校验 SHA-256。容器使用官方 `kasmvncserver` 启动。KasmVNC 要求 WebSocket 握手带同源的 `Origin`。两个服务共用仅在实验环境有效的临时密码，证书有效期七天。只将测试 CA 用于本次客户端连接，勿导入系统信任库。

在本机替换下面的主机和远端临时目录。仅复制 CA 公钥证书和临时密码，保留 SSH 转发运行。

```bash
host=lab-host
remote=/tmp/replace-with-remote-lab-path
lab=$(mktemp -d)
echo "$lab"
scp "$host:$remote/lab-ca.pem" "$lab/"
scp "$host:$remote/lab/password" "$lab/"
chmod 600 "$lab/password"
ssh -o ExitOnForwardFailure=yes -N \
    -L 127.0.0.1:18480:127.0.0.1:18480 \
    -L 127.0.0.1:18443:127.0.0.1:18443 \
    -L 127.0.0.1:18444:127.0.0.1:18444 "$host"
```

按[互通测试说明](../../docs/VNC-MATRIX.md#websocket-互通)执行测试，使用上一步输出的本机临时目录。桌面默认聚焦 `xterm -e cat`。可在 Docker 主机上用以下命令检查鼠标位置和焦点，容器名后缀可选 `ws` 或 `kasm`。

```bash
docker exec ferryvnc-web-lab-kasm xdotool getmouselocation
docker exec ferryvnc-web-lab-kasm xdotool getwindowfocus getwindowname
```

完成后退出 SSH 隧道，在 Docker 主机的实验目录执行 `./lab.sh stop`。该命令只停止带实验标签的两个容器，Docker 随后自动删除容器。确认不再需要实验环境后，可删除两侧的临时目录，以及 Docker 镜像 `ferryvnc-web-lab:ws` 和 `ferryvnc-web-lab:kasm`。
