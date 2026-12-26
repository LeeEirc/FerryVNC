# FerryVNC

[English](README.md) | 简体中文

FerryVNC 是一款跨平台 VNC 客户端，支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

Ferry 意为摆渡，寓意连接本地与远程桌面，便捷地传输文件。

- **[远程桌面](docs/GUIDE.md#远程桌面)** — 支持键鼠控制、只读查看、远端光标、组合键和手动刷新。可切换全屏、适应窗口和原始比例，滚动查看 4K 桌面。
- **[文件传输](docs/GUIDE.md#文件传输)** — 可在兼容的 UltraVNC 和 x11vnc 服务端浏览目录、批量上传和下载文件及文件夹。首次打开面板时查询文件权限。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 支持手动复制和按会话开启双向同步。远端支持 UTF-8 时可传输中文。
- **[连接管理](docs/GUIDE.md#连接管理)** — 支持 RFB 3.8，识别 Apple 3.889 和历史 UltraVNC 3.6。支持 VeNCrypt TLS 全程加密和 RA2ne、RA2ne_256 登录加密。可直连或使用 SOCKS5、SSH 代理。收藏不保存密码。
