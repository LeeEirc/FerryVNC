# FerryVNC

<img src="assets/Icon.png" align="right" width="96" height="96" alt="">

English | [简体中文](README.zh-CN.md)

FerryVNC is a cross-platform VNC client for macOS (Apple silicon), Linux (x64 and arm64), and Windows (x64). On Linux, it supports both X11 and Wayland.

Ferry means to carry across, reflecting FerryVNC’s focus on remote desktop access and file transfer.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/devices-dark.png">
  <img src="docs/screenshots/devices-grid.png" alt="FerryVNC on macOS showing six saved devices in card view" width="100%">
</picture>

<p align="center">
  macOS · <a href="docs/screenshots/devices-grid.png">Light</a> ·
  <a href="docs/screenshots/devices-dark.png">Dark</a> ·
  <a href="docs/screenshots/devices-list.png">List view</a> ·
  <a href="docs/screenshots/devices-details.png">Details</a>
</p>

## Features

- **[KasmVNC](docs/GUIDE.md#kasmvnc)** — Connect to standalone KasmVNC 1.5.2 over WSS with HTTPS Basic authentication. The native viewer supports WebP and QOI, UTF-8 text clipboard sync, and desktop resizing. Try `ferryvnc --protocol kasmvnc https://desktop.example.com --username alice`.
- **[WebSocket gateways](docs/GUIDE.md#websocket-网关)** — Use a native session window with a binary RFB endpoint such as `wss://gateway.example.com/websockify`. Supports WS and WSS, SSH and SOCKS5 routing, and custom gateway CAs.
- **[Device center](docs/GUIDE.md#连接管理)** — Search saved devices, star favorites and revisit recent connections in card or list view. Each remote desktop opens in its own window.
- **[Command line and links](docs/GUIDE.md#命令行与连接链接)** — Open a session directly with `ferryvnc 192.0.2.10:5900` or `ferryvnc --device "Lab PC"` on Linux. Scripts can set `FERRYVNC_PASSWORD` for one launch. On all three platforms, `ferryvnc://alice@192.0.2.10:5900` opens a temporary connection. Links reject embedded passwords and never use passwords from the environment or credential store.
- **[Remote desktop](docs/GUIDE.md#远程桌面)** — Control the remote desktop or connect in view-only mode. Use the remote cursor, send key combinations, refresh the screen, and switch between full screen, fit-to-window and scrollable original size. View one monitor or the entire desktop on servers that report a layout. Compatible UltraVNC servers can also switch the captured monitor. Single-monitor sessions can match the remote resolution to the window.
- **[Display modes](docs/GUIDE.md#画面模式)** — Auto starts lossless at up to 60 FPS, adapts encoding preferences to measured transfer and decode costs, and can enable Tight JPEG during sustained motion. Choose High Definition, Smooth or Data Saver for fixed settings. FerryVNC requests updates for the selected monitor and slows down background sessions.
- **[File transfer](docs/GUIDE.md#文件传输)** — Browse and transfer files and folders on compatible UltraVNC and x11vnc servers. The client checks file access when you open the panel.
- **[Text clipboard](docs/GUIDE.md#文本剪贴板)** — Copy text manually or enable two-way sync for the current session. Servers with UTF-8 support can transfer Chinese text.
- **[Connections](docs/GUIDE.md#连接管理)** — Supports RFB 3.8, Apple 3.889 and legacy UltraVNC 3.6 greetings. Connect directly or through SOCKS5 or SSH. Saved devices can use the system credential store, remember verified server fingerprints and import a private CA for strict TLS. The session prompts for a missing username when required.
- **[Authentication and diagnostics](docs/GUIDE.md#协议与登录认证)** — Negotiate automatically or choose a method in Advanced Options. Options include Tight, UltraVNC MS-Logon, VeNCrypt and full-session RA2 or RA2_256 encryption. The Windows x64 installer bundles GnuTLS for anonymous TLS. macOS and Linux use a local GnuTLS installation. Connection Info shows the offered and selected methods, encryption status, requested quality and actual display encodings.

See the [VNC server test matrix](docs/VNC-MATRIX.md) for compatibility and performance checks.
