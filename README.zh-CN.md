# FerryVNC

[English](README.md) | 简体中文

FerryVNC 是一款跨平台 VNC 客户端，支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

Ferry 意为摆渡，寓意连接本地与远程桌面，便捷地传输文件。

- **[远程桌面](docs/GUIDE.md#远程桌面)** — 支持键鼠控制、只读查看、远端光标、组合键和手动刷新。可切换全屏、适应窗口和原始比例，滚动查看 4K 桌面。
- **[文件传输](docs/GUIDE.md#文件传输)** — 连接启用 UltraVNC 文件传输的 x11vnc 后，可批量上传和下载文件及文件夹，浏览、新建目录、重命名和删除文件或空目录。传输期间仍可操作桌面。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 支持手动复制和按会话开启双向同步。远端支持 UTF-8 时可传输中文。
- **[连接管理](docs/GUIDE.md#连接管理)** — 支持直连、SOCKS5 和 SSH 代理、VeNCrypt TLS 证书校验及可选的断线自动重连。收藏不保存密码。
