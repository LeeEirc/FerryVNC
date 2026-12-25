# FerryVNC

[English](README.md) | 简体中文

FerryVNC 是一款跨平台 VNC 客户端，支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

Ferry 意为摆渡，寓意连接本地与远程桌面，便捷地传输文件。

- **[远程桌面](docs/GUIDE.md#远程桌面)** — 用键盘和鼠标操作远端，支持全屏、适应窗口和原始比例显示，可滚动查看 4K 桌面。
- **[文件传输](docs/GUIDE.md#文件传输)** — 连接启用 UltraVNC 文件传输的 x11vnc 后，可浏览目录、新建文件夹、批量上传和下载。传输期间仍可操作远程桌面。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 可在本机和远端之间双向复制文本，远端支持 UTF-8 时可传输中文。
- **[连接管理](docs/GUIDE.md#连接管理)** — 支持直连、SOCKS5 和 SSH 代理，可通过 VeNCrypt 建立 TLS 连接并校验证书。收藏不保存密码。
