# FerryVNC

<img src="assets/Icon.png" align="right" width="96" height="96" alt="">

English | [简体中文](README.zh-CN.md)

FerryVNC is a native, multi-window VNC client. Connect directly to a VNC server, through a WebSocket gateway, or to a standalone KasmVNC desktop without opening a browser.

FerryVNC runs on macOS (Apple silicon), Linux (x64 and arm64), and Windows (x64). On Linux, it supports both X11 and Wayland.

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

## Highlights

- **[Work on several desktops side by side](docs/GUIDE.md#远程桌面)** — Each window has its own scaling and display settings. When several sessions are visible, clipboard sync pauses. You can still send or receive text manually in the window you choose.
- **[Launch from a device page or script](docs/GUIDE.md#命令行与连接链接)** — Open a `ferryvnc://` link from your inventory or pass an address or saved device name to the command line. Both routes skip the device center.
- **[Keep working during file transfers](docs/GUIDE.md#文件传输)** — On compatible UltraVNC and x11vnc servers, drop local files and folders onto the file panel and confirm the destination to upload them together. Set separate upload and download limits while transfers run. Transfers continue with the panel hidden. For [x11vnc over native TLS](docs/X11VNC.md#原生-tls-文件传输), enable x11vnc compatibility in Advanced Options or pass `--x11vnc-files`.
- **[Adaptive picture quality](docs/GUIDE.md#画面模式)** — With the default settings, FerryVNC adjusts the frame rate and compression to network and decoding load. After about three seconds without screen changes, it requests a lossless refresh where needed to restore text detail.
- **[Troubleshoot in the session window](docs/GUIDE.md#连接进度与重试)** — Review the failed connection step and authentication options, then retry in place. If the desktop feels slow, check the actual encoding, frame rate, and time spent receiving, decoding, and submitting updates for display.

## Connection examples

On Linux, choose one command and substitute your address or device name. See the [command-line guide](docs/GUIDE.md#按地址或已保存设备连接) for the macOS and Windows paths.

```sh
ferryvnc 192.0.2.10:5900
ferryvnc --device "Lab PC"
ferryvnc --device "Lab PC" --quality smooth --max-fps 30 --encoding tight
ferryvnc studio.local --username alice --apple-high-performance --apple-displays 2
ferryvnc 'ferryvnc://alice@192.0.2.10?quality=smooth&max-fps=30&encoding=tight'
ferryvnc wss://gateway.example.com/websockify
ferryvnc --protocol kasmvnc https://desktop.example.com --username alice
ferryvnc kasmvnc://desktop.example.com --username alice --encoding h264 --max-fps 30
```

Save a [display mode, frame rate limit and preferred encoding](docs/GUIDE.md#画面偏好) per device in Advanced Options. Use More → Encoding and Frame Rate to adjust a live session without reconnecting. Command-line and in-session changes leave the saved device unchanged. The server chooses the actual encoding.

With both quality and encoding set to Auto, FerryVNC tries [H.264](docs/GUIDE.md#h264-视频) during sustained motion across a large area and requests lossless updates when the screen settles. This works with RFB Open H.264 and standalone KasmVNC with AVC software encoding enabled. Desktop installers include [FFmpeg](https://ffmpeg.org/) for H.264 and HEVC. FerryVNC tries hardware decoding with VideoToolbox on macOS, D3D11VA on Windows and VA-API on Linux. If the device or video format is unsupported, it falls back to software. Conventional VNC encodings remain available if the server does not support video.

Windows, macOS and Linux clients with an HEVC decoder can use experimental [Apple High Performance Screen Sharing](docs/GUIDE.md#apple-高性能屏幕共享) to connect directly to a Mac. All three clients support remote audio in this mode. Linux needs PulseAudio or PipeWire with PulseAudio compatibility. Enable it in Advanced Options or pass `--apple-high-performance`. The remote Mac’s physical display may go dark. If high performance is unavailable at startup, FerryVNC tries standard VNC.

Use More → Remote Audio to adjust the volume or mute a high performance session. FerryVNC aligns audio and video using sender timestamps, adapts its playback buffer to network conditions and retries the default output after a device failure. You can save audio settings and the hardware decoding preference per device in Advanced Options.

FerryVNC requests one virtual display by default. To request two, select two displays in Advanced Options or add `--apple-displays 2`. You can open them in separate windows once the Mac reports a dual-display layout.

Before using high frame rates, 4K or two displays, check the remote computer’s **available upload speed**. See the [bandwidth FAQ and settings for slower connections](docs/QA.md) (in Chinese).

Scripts can set `FERRYVNC_PASSWORD` for one launch. A browser or another app can open a temporary session with `ferryvnc://alice@192.0.2.10:5900`. Links reject embedded passwords and never read passwords from the environment or credential store.

## Features

- **[Device center](docs/GUIDE.md#连接管理)** — Search saved devices, star favorites, and revisit recent connections in card or list view. Device cards use built-in artwork and never capture the remote screen.
- **[WebSocket gateways](docs/GUIDE.md#websocket-网关)** — Connect to binary RFB endpoints such as websockify over WS or WSS, directly or through SSH or SOCKS5. WSS supports a custom gateway CA.
- **[KasmVNC](docs/GUIDE.md#kasmvnc)** — Tested with standalone KasmVNC 1.5.2 over WSS with HTTPS Basic authentication. Supports WebP and QOI, UTF-8 text clipboard sync, and desktop resizing. Kasm Workspaces session provisioning, web login forms, and file transfers are unavailable in this mode.
- **[Remote desktop](docs/GUIDE.md#远程桌面)** — Control the remote desktop or connect in view-only mode. Use the remote cursor, send key combinations, refresh the screen, and switch between full screen, fit-to-window and scrollable original size. Supported single-monitor sessions can match the remote resolution to the window.
- **[Multiple monitors](docs/GUIDE.md#显示器与分辨率)** — When the server reports a layout, view one monitor, show the entire desktop or open separate windows in the same session. UltraVNC servers that report only a monitor count support switching the captured monitor but cannot provide separate views.
- **[Display modes](docs/GUIDE.md#画面模式)** — Auto starts lossless at up to 60 FPS, adapts encoding preferences to measured transfer and decode costs, and can enable Tight JPEG during sustained motion. Choose High Definition, Smooth or Data Saver for fixed settings. FerryVNC requests updates for the selected monitor and slows down background sessions.
- **[File transfer](docs/GUIDE.md#文件传输)** — Open the panel to check permissions, manage remote folders, monitor progress, or cancel tasks. Reconnect before quitting the app to review interrupted or paused transfers and restart them individually from the beginning. If the server allows multiple connections, you can dedicate one to downloads and check each connection’s traffic in Performance Details.
- **[Text clipboard](docs/GUIDE.md#文本剪贴板)** — Copy text manually or enable two-way sync for the current session. Servers with UTF-8 support can transfer Chinese text. Sync pauses when the window loses focus and resumes with newly copied text only.
- **[Connections](docs/GUIDE.md#连接管理)** — Supports RFB 3.8, Apple 3.889 and legacy UltraVNC 3.6 greetings. Connect directly or through SOCKS5 or SSH. Saved devices can use the system credential store, remember verified server fingerprints and import a private CA for strict TLS. The session prompts for a missing username when required.
- **[Authentication and diagnostics](docs/GUIDE.md#协议与登录认证)** — Negotiate automatically or choose a method in Advanced Options. Options include Tight, UltraVNC MS-Logon, VeNCrypt and full-session RA2 or RA2_256 encryption. The macOS arm64 and Windows x64 packages bundle GnuTLS for anonymous TLS. Linux uses the system library. Connection Info shows the offered and selected methods, encryption status, requested quality and actual display encodings.

## Implementation and compatibility

FerryVNC implements the [RFB protocol](internal/rfb) in Go and uses NSGo for its [native desktop UI](internal/ui/desktop).

Tested servers include TigerVNC, x11vnc, Krfb, x0vncserver, and WayVNC. Authentication, clipboard, multi-monitor, and file transfer support vary by server and configuration. See the [test results](docs/TESTING.md) and [VNC server test matrix](docs/VNC-MATRIX.md).

*Ferry means to carry across, reflecting FerryVNC’s focus on remote desktop access and file transfer.*
