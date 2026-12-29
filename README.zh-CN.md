# FerryVNC

<img src="assets/Icon.png" align="right" width="96" height="96" alt="">

[English](README.md) | 简体中文

FerryVNC 是一款跨平台 VNC 客户端，支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

Ferry 意为摆渡，寓意连接本地与远程桌面，便捷地传输文件。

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

## 主要功能

- **[KasmVNC](docs/GUIDE.md#kasmvnc)** — 用原生窗口连接独立 KasmVNC 1.5.2 桌面，支持 WSS、HTTPS Basic 认证、WebP 和 QOI 解码、UTF-8 文本剪贴板与远程分辨率调整。可运行 `ferryvnc --protocol kasmvnc https://desktop.example.com --username alice`。
- **[WebSocket 网关](docs/GUIDE.md#websocket-网关)** — 原生窗口可连接 websockify 等标准二进制 RFB 网关。支持 WS、WSS、SSH 和 SOCKS5 代理以及自定义网关 CA。
- **[设备中心](docs/GUIDE.md#连接管理)** — 用卡片或列表管理设备，按名称、地址或用户名搜索，快速访问收藏与最近连接。每台设备的远程桌面在独立窗口中打开。
- **[命令行与连接链接](docs/GUIDE.md#命令行与连接链接)** — 跳过设备中心，直接打开独立会话窗口。Linux 下可运行 `ferryvnc 192.0.2.10:5900` 或 `ferryvnc --device "测试机"`。脚本可用 `FERRYVNC_PASSWORD` 传入本次密码。三端都支持 `ferryvnc://alice@192.0.2.10:5900`，链接不接受密码，也不会读取环境变量或已保存的密码。
- **[远程桌面](docs/GUIDE.md#远程桌面)** — 支持键鼠控制、只读查看、远端光标、组合键和手动刷新。可切换全屏、适应窗口和原始比例，滚动查看 4K 桌面。服务端报告多屏布局时，可查看单屏或整个桌面。兼容的 UltraVNC 服务端还可切换采集的屏幕。单屏会话可让远端分辨率跟随窗口。
- **[画面模式](docs/GUIDE.md#画面模式)** — 「自动」默认请求无损画面，最高 60 FPS。按实际传输和解码耗时调整编码优先级，持续高负载时可启用 Tight JPEG。也可选择「高清」「流畅」或「省流」。支持单屏区域更新、连续推送和后台降频。
- **[文件传输](docs/GUIDE.md#文件传输)** — 可在兼容的 UltraVNC 和 x11vnc 服务端浏览目录、批量上传和下载文件及文件夹。首次打开面板时查询文件权限。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 支持手动复制和按会话开启双向同步。远端支持 UTF-8 时可传输中文。
- **[连接管理](docs/GUIDE.md#连接管理)** — 支持 RFB 3.8，识别 Apple 3.889 和历史 UltraVNC 3.6。可直连或使用 SOCKS5、SSH 代理。会话可按需补填用户名。已保存的设备可选用系统凭据库记住密码、记住核对过的服务器指纹，或在严格 TLS 下导入自定义 CA。
- **[认证与诊断](docs/GUIDE.md#协议与登录认证)** — 默认自动协商，可在高级选项中指定认证方式。支持 Tight、UltraVNC MS-Logon、VeNCrypt 及 RA2 和 RA2_256 全程加密。Windows x64 安装包自带匿名 TLS 所需的 GnuTLS，macOS 和 Linux 使用本机运行库。连接信息显示服务端提供的认证方式、实际选择、加密状态、请求画质和实际画面编码。

开发与验证请参阅[真实 VNC 服务端测试矩阵](docs/VNC-MATRIX.md)。
