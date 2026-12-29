# WS、WSS 与 KasmVNC 互通环境

在专用 Linux Docker 主机上执行，需要 Bash、OpenSSL、curl、Docker 和可用的 Ubuntu 软件源。每个容器有独立的测试桌面，使用非 root 用户运行。仅向主机回环地址发布 TCP 端口，不共享宿主的显示和剪贴板。只读挂载实验目录内的临时凭据。请勿用于生产数据。

| 服务 | 测试地址 | 认证 |
| --- | --- | --- |
| websockify 转发 TigerVNC | `ws://127.0.0.1:18480/websockify` | VNC 密码 |
| 同一台 TigerVNC | `wss://127.0.0.1:18443/websockify` | VNC 密码 |
| KasmVNC 1.5.2 | `wss://127.0.0.1:18444/websockify` | HTTP Basic，用户名 `ferry` |
| KasmVNC 1.5.2 + H.264（可选） | `wss://127.0.0.1:18445/websockify` | HTTP Basic，用户名 `ferry` |
| LibVNCServer + Open H.264（可选） | `127.0.0.1:18446`、`ws://127.0.0.1:18447/websockify`、`wss://127.0.0.1:18448/websockify` | VNC 密码 |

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

如需更换 Ubuntu 镜像源，在构建前设置 `UBUNTU_MIRROR`，例如 `http://archive.ubuntu.com/ubuntu`。KasmVNC 支持 amd64 和 arm64 软件包，启动脚本会校验 SHA-256。容器使用官方 `kasmvncserver` 启动。KasmVNC 要求 WebSocket 握手带同源的 `Origin`。同一实验目录的服务共用临时密码，证书有效期七天。只将测试 CA 用于本次客户端连接，勿导入系统信任库。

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

## 命令行直连

在本机另开一个终端，设置 `lab` 为上面的本机临时目录。将 `ferryvnc` 替换为当前分支构建的可执行文件。以下命令把密码限定在单次启动中。

```bash
lab=/tmp/replace-with-local-lab-path
FERRYVNC_PASSWORD="$(cat "$lab/password")" ferryvnc ws://127.0.0.1:18480/websockify
FERRYVNC_PASSWORD="$(cat "$lab/password")" ferryvnc wss://127.0.0.1:18443/websockify --ca-file "$lab/lab-ca.pem"
FERRYVNC_PASSWORD="$(cat "$lab/password")" ferryvnc kasmvnc://127.0.0.1:18444 --username ferry --ca-file "$lab/lab-ca.pem"
```

## H.264 视频测试

在 **Linux Docker 主机** 上，进入已执行 `./lab.sh init` 且备有 `kasm.deb` 的实验目录。视频实例安装 FFmpeg 运行库，设置 `encoding.video_streaming_mode.codec` 为 `h264`，普通实例保留原设置，可用来验证回退。

```bash
./lab.sh h264
```

在 **客户端** 上执行端口转发。若视频实例使用了独立的实验目录，按上面的步骤从该目录取回实验 CA 和临时密码。

```bash
ssh -o ExitOnForwardFailure=yes -N -L 127.0.0.1:18445:127.0.0.1:18445 lab-host
```

客户端需有[可加载的 FFmpeg 动态库](../../docs/GUIDE.md#h264-视频)。另开终端，设置 `lab` 为本机临时目录，运行以下命令。会话测试在容器中输入测试文本，调整分辨率后恢复原尺寸，切换视频和图像编码。请只连接专用测试桌面，并保持容器中的 xterm 获得焦点。

```bash
lab=/tmp/replace-with-local-lab-path
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_H264=1 \
    go test -count=1 -v -run '^TestKasmH264Lab$' ./internal/session
FERRY_WEB_LAB="$lab" FERRY_WEB_H264=1 \
    go tool nsgo test -target macos -count=1 -run '^TestKasmH264WindowLab$' ./internal/ui/desktop
FERRYVNC_PASSWORD="$(cat "$lab/password")" ferryvnc kasmvnc://127.0.0.1:18445 \
    --username ferry --ca-file "$lab/lab-ca.pem" --quality smooth --max-fps 30 --encoding h264
```

在「连接信息」→「连接诊断」确认实际编码为 H.264。若只有首选编码显示 H.264，检查两端 FFmpeg 库、服务端视频配置和账号更改设置的权限。

## 标准 Open H.264 测试

在 **Linux Docker 主机** 上，进入已执行 `./lab.sh init` 的实验目录。这个目标单独构建 [LibVNCServer 上游示例 zippy](https://github.com/LibVNC/libvncserver/blob/583c971d54a1a5381d0f74ecc57ba9c913d63d74/examples/server/zippy.c)，无需 KasmVNC 安装包。脚本核对源码归档的 SHA-256。

```bash
commit=583c971d54a1a5381d0f74ecc57ba9c913d63d74
curl -fLsS "https://codeload.github.com/LibVNC/libvncserver/tar.gz/$commit" -o libvncserver.tar.gz
./lab.sh rfb-h264
```

在 **客户端** 上按前文复制临时密码和 CA，转发三个端口。

```bash
ssh -o ExitOnForwardFailure=yes -N \
    -L 127.0.0.1:18446:127.0.0.1:18446 \
    -L 127.0.0.1:18447:127.0.0.1:18447 \
    -L 127.0.0.1:18448:127.0.0.1:18448 lab-host
```

另开终端运行测试。用例通过 TCP、WS、WSS 连接同一台 1280 × 720 测试桌面，发送 `p` 和 `b` 交替绘制三色条和黑底文字，检查首帧、输入回显、颜色以及 H.264 与 ZRLE 的切换。手动测试请勿按 `q`，该键会退出示例程序。

```bash
lab=/tmp/replace-with-local-lab-path
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_RFB_H264=1 \
    go test -count=1 -v -run '^TestOpenH264Lab$' ./internal/session
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_RFB_H264=1 \
    go tool nsgo test -target macos -count=1 -run '^TestOpenH264WindowLab$' ./internal/ui/desktop
```

要验证客户端缺少解码器时的回退，可在两种视频服务均已转发且共用实验目录时执行以下命令。若凭据或目录不同，请分开运行，每次只设置相应的 `FERRY_WEB_RFB_H264` 或 `FERRY_WEB_H264`。

```bash
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_RFB_H264=1 FERRY_WEB_H264=1 \
    go test -count=1 -tags no_h264 -v -run '^TestVideoDecoderUnavailableLab$' ./internal/session
```

## 剪贴板与彩色图案测试

在本机仓库根目录执行。确认 `host` 和 `remote` 指向运行容器的主机及其临时目录，`lab` 指向本机临时目录。关闭其他连接同一桌面的客户端，按顺序运行测试。剪贴板响应脚本只操作 KasmVNC 容器内的 X 剪贴板，会覆盖其中的文本。

```bash
host=lab-host
remote=/tmp/replace-with-remote-lab-path
ssh "$host" "$remote/clipboard-test.sh" &
responder=$!
sleep 1
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_CLIP=1 \
    go test -count=1 -v -run '^TestKasmClipboardLab$' ./internal/session
wait "$responder"
```

可选的颜色测试需要 Docker 主机安装 C 编译器及 X11 开发库（Ubuntu 上的 `gcc` 和 `libx11-dev`）。脚本在主机上编译辅助程序，在容器的 1024 × 768 桌面右下角绘制 400 × 336 的 RGB 图案，90 秒后自动退出。测试切换高清、流畅、高清三档，检查真实编码和每个通道的像素值。

```bash
ssh "$host" "$remote/pattern.sh on" &&
    FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 FERRY_WEB_PATTERN=1 \
    go test -count=1 -v -run '^TestKasmColorsLab$' ./internal/session
ssh "$host" "$remote/pattern.sh off"
```

要测试 KasmVNC 视频颜色，请改用 18445 实例的凭据和转发，在两次 `pattern.sh` 调用中分别使用 `on h264` 和 `off h264`，并为同一测试增加 `FERRY_WEB_H264=1`。该选项直接检查 H.264 和原图的平均绝对色差。

## 清理

完成后退出 SSH 隧道。在 Docker 主机执行 `docker stop ferryvnc-web-lab-h264` 或 `docker stop ferryvnc-web-lab-rfb-h264` 可分别关闭对应的视频实例。实验目录中的 `./lab.sh stop` 会关闭该主机上带实验标签的全部四种容器，Docker 随后自动删除已停止的容器。确认不再需要实验环境后，可删除两侧的临时目录和相应的 `ferryvnc-web-lab` 镜像。
