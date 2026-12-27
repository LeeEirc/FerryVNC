# FerryVNC

<img src="assets/Icon.png" align="right" width="96" height="96" alt="">

English | [简体中文](README.zh-CN.md)

FerryVNC is a cross-platform VNC client for macOS (Apple silicon), Linux (x64 and arm64), and Windows (x64). On Linux, it supports both X11 and Wayland.

Ferry means to carry across, reflecting FerryVNC’s focus on remote desktop access and file transfer.

- **[Device center](docs/GUIDE.md#连接管理)** — Search saved devices, star favorites and revisit recent connections in card or list view. Each remote desktop opens in its own window.
- **[Remote desktop](docs/GUIDE.md#远程桌面)** — Control the remote desktop or connect in view-only mode. Use the remote cursor, send key combinations, refresh the screen, and switch between full screen, fit-to-window and scrollable original size. On compatible servers, view one remote monitor or the entire desktop. Single-monitor sessions can also match the remote resolution to the window.
- **[File transfer](docs/GUIDE.md#文件传输)** — Browse and transfer files and folders on compatible UltraVNC and x11vnc servers. The client checks file access when you open the panel.
- **[Text clipboard](docs/GUIDE.md#文本剪贴板)** — Copy text manually or enable two-way sync for the current session. Servers with UTF-8 support can transfer Chinese text.
- **[Connections](docs/GUIDE.md#连接管理)** — Supports RFB 3.8, Apple 3.889 and legacy UltraVNC 3.6 greetings. Connect directly or through SOCKS5 or SSH. Authentication is automatic by default, with support for full-session RA2 and RA2_256 encryption. Choose a method in Advanced Options and check the negotiated method and encryption in Connection Info. Saved connections can optionally use the system credential store.
