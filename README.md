# FerryVNC

English | [简体中文](README.zh-CN.md)

FerryVNC is a cross-platform VNC client for macOS (Apple silicon), Linux (x64 and arm64), and Windows (x64). On Linux, it supports both X11 and Wayland.

Ferry means to carry across, reflecting FerryVNC’s focus on remote desktop access and file transfer.

- **[Remote desktop](docs/GUIDE.md#远程桌面)** — Control the remote desktop or connect in view-only mode. Use the remote cursor, send key combinations, refresh the screen, and switch between full screen, fit-to-window and scrollable original size.
- **[File transfer](docs/GUIDE.md#文件传输)** — Browse and transfer files and folders on compatible UltraVNC and x11vnc servers. The client checks file access when you open the panel.
- **[Text clipboard](docs/GUIDE.md#文本剪贴板)** — Copy text manually or enable two-way sync for the current session. Servers with UTF-8 support can transfer Chinese text.
- **[Connections](docs/GUIDE.md#连接管理)** — Supports RFB 3.8, Apple 3.889 and legacy UltraVNC 3.6 greetings. Use VeNCrypt TLS for the whole session or RA2ne / RA2ne_256 for login encryption only. Connect directly or through SOCKS5 or SSH. Favorites never store passwords.
