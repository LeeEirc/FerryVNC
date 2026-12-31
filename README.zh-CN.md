# FerryVNC

<img src="assets/Icon.png" align="right" width="96" height="96" alt="">

[English](README.md) | 简体中文

FerryVNC 是一款原生多窗口 VNC 客户端。你可以在同一个应用里直连 VNC 服务端、通过 WebSocket 网关访问远程桌面，或连接独立部署的 KasmVNC，无需打开浏览器。

支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/devices-dark.png">
  <img src="docs/screenshots/devices-grid.png" alt="macOS 上的 FerryVNC 设备中心，以卡片形式展示六台已保存的设备" width="100%">
</picture>

<p align="center">
  macOS · <a href="docs/screenshots/devices-grid.png">浅色</a> ·
  <a href="docs/screenshots/devices-dark.png">深色</a> ·
  <a href="docs/screenshots/devices-list.png">列表</a> ·
  <a href="docs/screenshots/devices-details.png">设备详情</a>
</p>

## 产品特色

- **[并排操作多个桌面](docs/GUIDE.md#远程桌面)** — 每个会话都有独立窗口，可分别设置缩放方式和画质。多个会话同时可见时，剪贴板会暂停自动同步，你仍可在目标窗口手动收发文本。
- **[从资产页面或脚本直达桌面](docs/GUIDE.md#命令行与连接链接)** — 点击资产页面上的 `ferryvnc://` 链接，或在脚本中指定地址或已保存的设备名，即可跳过设备中心，直接打开会话。
- **[边传文件，边操作桌面](docs/GUIDE.md#文件传输)** — 在兼容的 UltraVNC 和 x11vnc 上，可把本机文件和文件夹一起拖到远端文件面板，确认目标后批量上传。上传和下载可分别限速，收起面板后仍会继续传输。[x11vnc 原生 TLS 文件传输](docs/X11VNC.md#原生-tls-文件传输)可在高级选项中开启，也可使用 `--x11vnc-files`。
- **[自适应画质](docs/GUIDE.md#画面模式)** — 默认设置下，客户端根据网络和解码负载调整帧率与压缩方式。画面静止约 3 秒后，客户端会按需请求无损刷新，恢复文字细节。
- **[在会话窗口排查问题](docs/GUIDE.md#连接进度与重试)** — 连接失败时可查看出错阶段和认证协商详情，在原窗口重试。画面卡顿时可查看实际编码、帧率，以及数据读取、解码和渲染提交各自的耗时。

## 连接示例

在 Linux 上任选一条命令，将地址或设备名替换为自己的。macOS 和 Windows 的启动路径见[命令行指南](docs/GUIDE.md#按地址或已保存设备连接)。

```sh
ferryvnc 192.0.2.10:5900
ferryvnc --device "测试机"
ferryvnc --device "测试机" --quality smooth --max-fps 30 --encoding tight
ferryvnc studio.local --username alice --apple-high-performance --apple-displays 2
ferryvnc 'ferryvnc://alice@192.0.2.10?quality=smooth&max-fps=30&encoding=tight'
ferryvnc wss://gateway.example.com/websockify
ferryvnc --protocol kasmvnc https://desktop.example.com --username alice
ferryvnc kasmvnc://desktop.example.com --username alice --encoding h264 --max-fps 30
```

在设备的「高级选项」中可保存[画面模式、帧率上限和首选编码](docs/GUIDE.md#画面偏好)。连接后可在「更多 → 编码与帧率」中直接调整，无需重新登录。命令行和窗口里的临时设置只影响本次会话，实际编码由服务端选择。

画面模式和首选编码均为自动时，持续大面积变化会触发 [H.264 视频](docs/GUIDE.md#h264-视频)试用，静止后恢复无损画面。支持 RFB Open H.264 和启用 AVC 软件编码的独立 KasmVNC。桌面安装包自带 [FFmpeg](https://ffmpeg.org/)。H.264 和 HEVC 优先使用 macOS VideoToolbox、Windows D3D11VA 或 Linux VA-API，设备或格式不支持时自动切换到软件解码。服务端不支持时仍可使用常规 VNC 编码。

Windows、macOS 和 Linux 客户端具备 HEVC 解码能力时，均可直连 Mac 使用实验性的 [Apple 高性能屏幕共享](docs/GUIDE.md#apple-高性能屏幕共享)。三端均支持此模式下的远端声音。Linux 需使用 PulseAudio 或启用 PulseAudio 兼容服务的 PipeWire。在「高级选项」中勾选此模式，或指定 `--apple-high-performance`。远端 Mac 的实体屏幕可能变黑。启动时高性能模式不可用会尝试标准 VNC。

在高性能会话中打开「更多 → 远端声音」即可调节音量或静音。客户端按发送时间对齐音视频，随网络状况调整播放缓冲，并在音频设备异常后自动重试。「高级选项」可按设备保存音量、静音状态和硬件解码偏好。

默认请求一台虚拟显示器。可将「虚拟显示器」设为「2 台」，或加上 `--apple-displays 2`。远端 Mac 返回双屏布局后，即可分窗查看。

准备使用高帧率、4K 或双屏时，先看远端的**可用上行带宽**。参见[带宽问答与低带宽设置建议](docs/QA.md)。

脚本可通过 `FERRYVNC_PASSWORD` 为本次启动传入密码。浏览器或其他应用可通过 `ferryvnc://alice@192.0.2.10:5900` 打开临时会话。链接不接受密码，也不会读取环境变量或已保存的密码。

## 主要功能

- **[设备中心](docs/GUIDE.md#连接管理)** — 用卡片或列表管理设备，按名称、地址或用户名搜索，快速访问收藏与最近连接。卡片使用内置插画，不采集远程桌面截图。
- **[WebSocket 网关](docs/GUIDE.md#websocket-网关)** — 通过 WS 或 WSS 连接 websockify 等网关的二进制 RFB 端点。支持 SSH 和 SOCKS5 代理，WSS 可使用自定义网关 CA。
- **[KasmVNC](docs/GUIDE.md#kasmvnc)** — 已验证独立部署的 KasmVNC 1.5.2，支持 WSS、HTTPS Basic 认证、WebP 和 QOI 解码、UTF-8 文本剪贴板与远程分辨率调整。暂不支持 Kasm Workspaces 会话分配、网页登录或文件传输。
- **[远程桌面](docs/GUIDE.md#远程桌面)** — 支持键鼠控制、只读查看、远端光标、组合键和手动刷新。可切换全屏、适应窗口和原始比例，滚动查看 4K 桌面。兼容的单屏会话可让远端分辨率跟随窗口。
- **[多显示器](docs/GUIDE.md#显示器与分辨率)** — 服务端报告多屏布局时，可查看单屏或整个桌面，也可在同一会话中分窗查看。若 UltraVNC 只报告显示器数量，可请求服务端切换采集的屏幕，无法分窗。
- **[画面模式](docs/GUIDE.md#画面模式)** — 「自动」默认请求无损画面，最高 60 FPS。按实际传输和解码耗时调整编码优先级，持续高负载时可启用 Tight JPEG。也可选择「高清」「流畅」或「省流」。支持单屏区域更新、连续推送和后台降频。
- **[文件传输](docs/GUIDE.md#文件传输)** — 打开面板时检查权限，可管理远端目录、查看进度和取消任务。退出应用前，重连后可核对中断或暂停的任务，逐项从头重传。服务端允许多连接时，可开启独立下载，在「性能详情」里分别查看桌面和下载连接的速率。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 可手动复制或按会话开启双向同步。远端支持 UTF-8 时可传输中文。窗口失去焦点时暂停自动同步，恢复后只同步新复制的文本。
- **[连接管理](docs/GUIDE.md#连接管理)** — 支持 RFB 3.8，识别 Apple 3.889 和历史 UltraVNC 3.6。可直连或使用 SOCKS5、SSH 代理。会话可按需补填用户名。已保存的设备可选用系统凭据库记住密码、记住核对过的服务器指纹，或在严格 TLS 下导入自定义 CA。
- **[认证与诊断](docs/GUIDE.md#协议与登录认证)** — 默认自动协商，可在高级选项中指定认证方式。支持 Tight、UltraVNC MS-Logon、VeNCrypt 及 RA2 和 RA2_256 全程加密。macOS arm64 和 Windows x64 安装包自带匿名 TLS 所需的 GnuTLS，Linux 使用系统运行库。连接信息显示服务端提供的认证方式、实际选择、加密状态、请求画质和实际画面编码。

## 实现与兼容性

FerryVNC 用 Go 独立实现 [RFB 协议](internal/rfb)，用 NSGo 构建[原生桌面界面](internal/ui/desktop)。

已与 TigerVNC、x11vnc、Krfb、x0vncserver、WayVNC 等服务端做过互通测试。认证、剪贴板、多屏和文件传输支持因服务端和配置而异，详见[测试记录](docs/TESTING.md)和[服务端测试矩阵](docs/VNC-MATRIX.md)。

*Ferry 意为摆渡，寓意连接本地与远程桌面，便捷地传输文件。*
