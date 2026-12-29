# 真实 VNC 服务端测试矩阵

在仓库根目录运行 `scripts/test-vnc-matrix.sh`。需要 Bash、项目使用的 Go 版本和支持 BuildKit 的本机 Linux 容器环境（amd64 或 arm64）。普通 `go test ./...` 在没有配置测试地址时会跳过此测试。

```sh
# 全部六个容器服务，另加已配置的外部测试实例
scripts/test-vnc-matrix.sh

# 只测试指定服务，缩短开发时的反馈时间
FERRY_MATRIX_SAMPLES=5 scripts/test-vnc-matrix.sh tigervnc tightvnc x11vnc
```

构建时需要访问 Ubuntu 软件源。包含 TurboVNC 时还会从其 GitHub 发布页获取固定版本的安装包，验证 SHA256 后解包。测试阶段为每个服务单独启动非 root 容器，禁用外部网络，不映射端口，也不挂载宿主桌面或源码目录。测试二进制和图案脚本通过只读临时目录传入。容器退出后自动清理，镜像可复用。

| 参数 | 测试环境 | 负载 |
| --- | --- | --- |
| `tigervnc` | Xtigervnc，临时 VNC 密码 | 动态图案 |
| `tightvnc` | Linux Xtightvnc，临时 VNC 密码 | 动态图案 |
| `x11vnc` | Xvfb + x11vnc，临时密码，开启 UltraVNC 兼容模式 | 动态图案 |
| `wayvnc` | Sway 无头输出 + Xwayland，容器内无认证 | 动态图案 |
| `turbovnc` | TurboVNC Xvnc，两个 640×720 虚拟显示器，临时 VNC 密码 | 动态图案 |
| `qemu` | 暂停的具名 QEMU 虚拟机，无磁盘，容器内无认证 | 静态全屏刷新 |

TigerVNC 性能采样完成后，容器另起一个只监听专用 Unix 套接字的实例，提供 `TLSVnc,VncAuth`。该测试验证自动协商选中 TLSVNC、确认后才读取临时密码，并校验首帧图案。它不计入性能采样，也不会对外部实例执行自动确认。

## 远端桌面兼容性测试

在 Mac 或 Linux 客户端上运行 Go 测试，将四个独立的虚拟桌面部署在一台可通过 SSH 登录的 Linux Docker 主机上。主机需有 Bash、OpenSSL 3 和 Docker，客户端需要支持 Unix 套接字转发的 OpenSSH。以下命令在客户端仓库根目录执行，替换 `host` 即可。

```sh
host=eric-buildx
remote=$(ssh "$host" 'mktemp -d /tmp/ferryvnc-compat.XXXXXXXX')
scp scripts/vnc-matrix/compat.Dockerfile scripts/vnc-matrix/compat-lab.sh \
    scripts/vnc-matrix/compat-server.sh scripts/vnc-matrix/scene.py "$host:$remote/"
ssh "$host" "cd '$remote' && bash compat-lab.sh init && bash compat-lab.sh start"

# 只读动态图案、认证校验和独立会话窗口
scripts/test-vnc-compat.sh "$host" "$remote"

# 仅限上述专用环境，添加交互验证和 macOS 原生窗口测试
FERRY_COMPAT_INPUT=1 FERRY_COMPAT_NATIVE=macos FERRY_MATRIX_SAMPLES=30 \
    scripts/test-vnc-compat.sh "$host" "$remote"

# 停止并移除这份环境创建的容器。保留镜像和测试配置以供再次 start
ssh "$host" "cd '$remote' && bash compat-lab.sh stop"
```

| 服务端 | 虚拟桌面 | 预期协商 | 客户端回环端口 |
| --- | --- | --- | --- |
| Krfb | Xvfb，启用无人值守访问 | VNC 密码 | 19591 |
| x0vncserver（Ubuntu 的 `X0tigervnc`） | Xvfb，提供 X509Vnc 和 VncAuth | X509VNC | 19592 |
| WayVNC | Sway 无头输出 | X509Plain | 19593 |
| WayVNC | 单独的 Sway 无头输出 | RA2_256 | 19594 |

x0vncserver 另有一个仅通过 Unix 套接字访问的默认配置实例。测试检查 `TLSVnc,VncAuth` 共存时是否选择 TLSVNC，并确认只在测试回调接受该方式后读取一次性密码和校验首帧。客户端缺少 GnuTLS 时单独跳过此项。

每个容器使用非 root 用户和 `--network none`，不挂载宿主桌面。远端 VNC 和图案控制端点通过私有目录下的 Unix 套接字转发。客户端脚本只在本次测试中监听本机回环端口，结束后关闭隧道并移除本地临时目录。初始化会生成随机测试密码、有效期 7 天的 CA 和服务器证书，以及独立的 RSA 密钥。客户端仅复制临时密码、公开证书、公钥和版本信息。证书过期后停止旧环境，在新目录中重新初始化。

默认进行 1280×720 图案采样、切换画质与编码、校验首帧和窗口认证信息。设置 `FERRY_COMPAT_INPUT=1` 后，测试会重新连接，核对图案后向虚拟桌面发送一次点击、按键和带中文的临时文本，检查双向剪贴板和分辨率调整。WayVNC 通过原生 Wayland 剪贴板收发。测试不读写本机系统剪贴板。设置 `FERRY_COMPAT_NATIVE=macos` 可用 NSGo 原生窗口代替模拟窗口。

## 外部专用测试实例

只接入隔离、空闲、允许共享连接的测试桌面。通过本机服务或已建立的端口转发连接，地址只接受数字回环 IP 和端口。用权限受限的文件提供一次性测试密码，不要把实际密码写在命令行中。客户端使用只读模式，不发键鼠、不写剪贴板、不启动文件传输、不保存屏幕内容。需要交互式信任确认的认证方式会失败，测试不会自动信任未验证的身份。

```sh
FERRY_MATRIX_ULTRAVNC_ADDR=127.0.0.1:15901 \
FERRY_MATRIX_ULTRAVNC_PASSWORD_FILE=/path/to/test-password \
scripts/test-vnc-matrix.sh ultravnc

FERRY_MATRIX_APPLE_ADDR=127.0.0.1:15902 \
FERRY_MATRIX_APPLE_USER=test-user \
FERRY_MATRIX_APPLE_PASSWORD_FILE=/path/to/test-password \
scripts/test-vnc-matrix.sh apple
```

可选目标为 `ultravnc`、`tightvnc-windows`、`apple`、`realvnc`、`krfb`、`x0vncserver` 和 `wayvnc-auth`。将名称转为大写，连字符换成下划线，添加前缀 `FERRY_MATRIX_`，后接 `_ADDR`、`_USER`、`_PASSWORD_FILE`、`_AUTH` 或 `_CA_FILE`，例如 `FERRY_MATRIX_WAYVNC_AUTH_CA_FILE`。指定 CA 的普通 VNC 直连要求严格 TLS，证书须匹配回环地址。默认自动协商，也可指定项目支持的认证方式，如 `vnc`。未配置地址时输出 `SKIP`，不计入通过的服务。只选择外部实例时不需要 Docker。RealVNC 入口只适用于允许标准 RFB 直连的实例，不涉及云连接。

任意其他专用测试实例也可以直接调用 Go 测试。Windows 可运行在仓库根目录交叉编译出的测试程序，使用相同的环境变量。PowerShell 里可运行 `.\matrix.test.exe '-test.run' '^TestVNCServerMatrix$' '-test.v'`。

```sh
FERRY_MATRIX_SERVER=lab FERRY_MATRIX_ADDR=127.0.0.1:15903 \
FERRY_MATRIX_PASSWORD_FILE=/path/to/test-password \
go test -count=1 -v -run '^TestVNCServerMatrix$' ./internal/session

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o matrix.test.exe ./internal/session
```

## 数据口径与 CI

[GitHub Actions 工作流](../.github/workflows/vnc-matrix.yml) 在相关代码的拉取请求或手动触发时运行六个容器服务、单元测试和无损解码基准，并保存日志、JSONL 和基准结果。Windows 任务分别测试缺少运行库和使用固定版本 DLL 的情形，要求真实 GnuTLS 内存握手及读写通过。

每个成功完成采样的服务输出一行带 `VNC_MATRIX` 标记的 JSON。默认 30 轮，`FERRY_MATRIX_SAMPLES` 可设为 1 到 1000。单次更新等待最多 8 秒，每个服务总计最多 2 分钟，静态服务可能主动降低刷新频率。可在固定机器上为同一服务设置 `FERRY_MATRIX_MAX_P95`，例如 `100ms`，超出阈值会返回失败。默认只校验连接、解码和刷新正确性。任一服务失败，脚本跑完剩余服务后返回非零。

```bash
set -o pipefail
scripts/test-vnc-matrix.sh | tee matrix.log
sed -n 's/^.*VNC_MATRIX //p' matrix.log > matrix.jsonl
```

- `banner`、`rfb` 和 `auth` 记录服务端宣告版本、最终使用的协议版本和认证结果。`initial_preference` 与 `initial_encoding` 记录首选和实际首帧主编码。
- `handshake_ms` 从拨号开始计到会话建立，`first_pixel_ms` 从拨号计到首次有效像素更新。随后切换到流畅画质并执行一次完整刷新。`first_change_ms` 单独记录下一次预热更新，后续计时排除握手、预热和编码切换。
- `pattern` 在 1280×720 的虚拟桌面上交替显示两张全彩图案。每轮从发出本地图案切换指令计到客户端解码并验证四角颜色和图案内一块 8×8 纹理的平均颜色，允许少量 JPEG 误差。更新依靠正常增量请求或连续推送。
- `refresh` 用于 QEMU 和外部实例。每轮主动请求完整刷新，过滤已开始的旧消息，检查收到的像素更新是否覆盖分布在全屏的九个采样点。RFB 没有对应的请求编号，其他同时发生的全屏变化仍可能干扰结果。此模式不校验画面颜色。
- `cycles_per_second` 是串行完成的更新轮数除以采样秒数。`p50_ms`、`p95_ms`、`p99_ms` 按百分比乘样本数向上取整后选取有序样本。这个测试不启动界面，不测上屏帧率或键鼠到显示器的延迟。对比趋势时保持服务版本、运行机器、负载模式、分辨率和采样数一致。
- `pixel_updates`、`pixel_bytes`、`receive_ms`、`decode_ms` 累计采样期间消费的像素消息及耗时，一轮可能包含多条消息。`rx_bytes`、`tx_bytes` 是采样窗口内连接的实际流量，包含其他协议消息，读缓冲可能跨越采样边界。
- `encoding` 是测速结束时最后一次像素更新中面积最大的编码。`other_encodings` 包含截至该时刻会话中观察到的其他编码。`jpeg_decoder` 为空表示没有观察到 JPEG。测速结束后关闭连续推送，再做单独的编码切换。动态图案服务会追加 Q75、4:2:2 和 Q55、4:2:0 测试。`jpeg_probes` 以请求的色度采样为键，值为实际主编码。收到 JPEG 不能证明对方采纳了指定质量或采样方式。
- 无损测试依次请求 Tight、ZRLE、Zlib 和 Hextile。仅动态图案服务额外测试 Raw。`lossless_probes` 记录各首选项对应的实际主编码。为减少切换前在途更新的干扰，动态服务在完整刷新后再变更一次图案，静态服务再请求一次完整刷新。服务端可以忽略首选项，断流、超时、解码错误或图案不符会使测试失败。
- TurboVNC 还会选中右屏，在增量拉取和可用的连续推送模式下分别校验选区像素，随后切回全桌面并校验两侧。`region_probe` 记录采样期间只观察到右屏更新（`right`），或还观察到选区外更新（`full`）。

## WebSocket 互通

可在独立的 Linux Docker 测试机上准备 [websockify 与 KasmVNC 实验环境](../scripts/webvnc-lab/)，通过 SSH 转发到本机回环端口。在仓库根目录执行以下命令，将 `lab` 换成本机保存测试用 `lab-ca.pem` 和 `password` 的临时目录。

```sh
lab=/tmp/replace-with-local-lab-path
for mode in ws wss kasmvnc; do
    user=
    case "$mode" in
        ws) port=18480 ;;
        wss) port=18443 ;;
        kasmvnc) port=18444; user=ferry ;;
    esac
    FERRY_MATRIX_ADDR="127.0.0.1:$port" FERRY_MATRIX_SERVER="$mode" FERRY_MATRIX_SAMPLES=12 \
    FERRY_MATRIX_TRANSPORT="$mode" FERRY_MATRIX_WEB_PATH=/websockify FERRY_MATRIX_USER="$user" \
    FERRY_MATRIX_PASSWORD_FILE="$lab/password" FERRY_MATRIX_CA_FILE="$lab/lab-ca.pem" \
    go test -count=1 -v -run '^TestVNCServerMatrix$' ./internal/session || break
done
FERRY_WEB_LAB="$lab" go test -count=1 -run '^TestWebGateway(Reconnect|VideoFallback)Lab$' ./internal/app
FERRY_WEB_LAB="$lab" go test -count=1 -run '^TestWebVNCWindow$' ./internal/ui/desktop
```

重连测试在三种连接收到首帧后分别关闭底层连接，检查重试策略并重新拨号读取画面。窗口测试用模拟 UI 驱动连接真实服务端，覆盖 CLI 密码、链接手动登录、会话首帧和关闭。测试对系统链接单独注入实验 CA 来模拟系统信任，链接本身不能指定 CA。

本机有 FFmpeg 时，回退测试还会对上述三个常规端点请求 H.264，核对服务端使用备用编码且两次连接均保留 24 FPS 上限。启用视频的测试分别使用 18445 端口的 [KasmVNC AVC](../scripts/webvnc-lab/README.md#h264-视频测试) 和 18446 至 18448 端口的 [LibVNCServer Open H.264](../scripts/webvnc-lab/README.md#标准-open-h264-测试)。

仅在专用容器中开启交互测试。请保持虚拟桌面上的 xterm 获得焦点。下面的用例会发送测试按键和鼠标位置、调整并恢复桌面分辨率，以及让第二个客户端加入和离开同一桌面。另见[剪贴板与彩色图案测试](../scripts/webvnc-lab/README.md#剪贴板与彩色图案测试)。

```sh
FERRY_WEB_LAB="$lab" FERRY_WEB_INTERACTIVE=1 \
    go test -count=1 -v -run '^TestKasm(Input|Resize|Shared)Lab$' ./internal/session
```
