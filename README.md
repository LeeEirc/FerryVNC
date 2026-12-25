# FerryVNC

FerryVNC 是一款跨平台 VNC 客户端，支持 macOS（Apple 芯片）、Linux（x64、arm64）和 Windows（x64）。Linux 下支持 X11 和 Wayland。

- **[远程桌面](docs/GUIDE.md#远程桌面)** — 用键盘和鼠标操作远端，支持全屏、适应窗口和原始比例显示，可滚动查看 4K 桌面。
- **[文件传输](docs/GUIDE.md#文件传输)** — 连接启用 UltraVNC 文件传输的 x11vnc 后，可浏览目录、新建文件夹、批量上传和下载。传输期间仍可操作远程桌面。
- **[文本剪贴板](docs/GUIDE.md#文本剪贴板)** — 可在本机和远端之间双向复制文本，远端支持 UTF-8 时可传输中文。
- **[连接管理](docs/GUIDE.md#连接管理)** — 可收藏常用连接，不保存密码。支持通过 VeNCrypt 建立 TLS 连接并校验证书。

## 名称由来 / About the Name

**中文：** Ferry 意为渡船、摆渡，VNC 是 Virtual Network Computing（虚拟网络计算）的缩写。FerryVNC 寓意在本地与远程桌面之间架起一座桥梁，让远程操作和文件传输像摆渡一样简单、自然，不受操作系统的限制。

**English:** Ferry refers to carrying people or goods between places, while VNC stands for Virtual Network Computing. FerryVNC takes its name from the idea of bridging local and remote desktops, making remote interaction and file transfer simple and seamless across platforms.
