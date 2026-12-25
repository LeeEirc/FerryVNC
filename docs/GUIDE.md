# FerryVNC 使用与构建

[连接管理](#连接管理) · [远程桌面](#远程桌面) · [文件传输](#文件传输) · [启动与构建](#启动与构建) · [发布](#发布) · [测试与验收](TESTING.md)

## 连接管理

分别填写主机名或 IP 地址和端口（默认 `5900`），IPv6 也按此方式填写。按服务器要求输入用户名和密码，点击「连接」。点击「收藏」会将地址、端口、用户名和两个开关保存到用户配置目录的 `FerryVNC/favorites.json`。重连时需重新输入密码。

**普通 VNC 可能明文传输画面、键鼠、剪贴板和文件。** 跨不可信网络时，请使用受信的加密隧道，或勾选「要求 TLS」连接支持 VeNCrypt 且证书可信的服务器。勾选后，客户端会拒绝明文连接和证书错误。工具栏只显示 VNC 连接本身的加密状态，无法识别外部隧道。

## 远程桌面

点击画面后即可操作远端。工具栏可切换全屏、适应窗口和原始比例。缩放后文字模糊时，切回「原始比例」并滚动查看。若仍有缺字或方框，请检查远端应用的字体和 UTF-8 环境。

### 文本剪贴板

「发送文本」将本机剪贴板文本加入发送队列，远端不会确认粘贴结果。「接收文本」把最近收到的远端文本复制到本机。远端仅支持 Latin-1 时，客户端会拦截中文并提示。中文可通过 UTF-8 剪贴板传输，输入法透传尚未验证。

### Linux 显示

Linux 需要 GTK 4.14 或更新版本、Pango 和 Cairo。显示中文需安装相应字体，例如 Ubuntu 的 `fonts-noto-cjk`。GDK 自动选择 X11 或 Wayland。客户端使用 Wayland 时仍可连接共享 X11 桌面的 x11vnc。

在已登录的 Wayland 会话中，保留 `WAYLAND_DISPLAY` 和 `XDG_RUNTIME_DIR`，可用以下命令指定 [Wayland 后端](https://docs.gtk.org/gtk4/wayland.html)。示例使用默认版本的 x64 构建。

```sh
GDK_BACKEND=wayland ./dist/FerryVNC-0.1.0-linux_x64/FerryVNC
```

## 文件传输

1. 服务端为 x11vnc 启用 `-ultrafilexfer`。文件访问权限取决于运行 x11vnc 的账号，请使用专用非特权账号并限制目录权限。
2. 连接前勾选「x11vnc 文件传输」。此选项默认关闭，不提供加密。首次展开「文件」时才查询权限，仅在服务端声明 RFB 3.6 并授权后启用。若探测导致断开，可重新输入密码并选「仅连接桌面」。
3. 点击目录进入，或点击路径输入绝对路径。可返回上一级、刷新和新建子目录。上传可多选本地普通文件，下载单个文件时选择保存名，批量下载时选择目录。

任务依次执行，收起面板不会中断传输。可取消排队或正在执行的任务，部分失败可手动重试。上传期间客户端优先发送键鼠事件，x11vnc 仍可能延迟刷新画面。详见[传输性能实测](TESTING.md#性能数据)。

### 文件限制

- 单个文件可为 0 至 4,294,967,294 字节。协议路径和临时路径均须短于 260 字节。
- 文件名使用 UTF-8，支持中文、空格和逗号。禁止控制符、反斜杠、星号及跨目录文件名。不能上传点文件。
- 不支持递归传输、断点续传、拖拽、删除或手动改名。

### 重名与中断

**只向没有其他写入者的目录上传。** 客户端在上传前和提交前检查重名，发现同名文件就跳过。服务端最终改名时仍可能覆盖其他程序刚写入的文件。远端临时文件长度和改名回执都匹配后，客户端才会显示上传完成。

- **上传结果待确认** — 中断可能留下 `FerryVNC-<随机值>.part`。若未收到改名回执，在退出应用前用相同的主机、端口、用户名和选项重连。文件功能可用时会自动刷新原目录一次。核对目标和临时文件的路径及内容后点击「已核对」。客户端不会自动重传或删除远端临时文件。若需退出，请先记下路径。
- **下载提交失败** — 下载先写入目标目录的 `.FerryVNC-*.part`。接收完成、长度匹配并关闭文件后，通过硬链接创建目标，避免替换已有路径。文件系统不支持时，按提示取回临时文件。取消或接收失败时会清理未完成的下载。
- **文件功能暂停** — 传输中取消、应答超时或无法确认消息归属时，后续任务会暂停。若仍能解析 RFB 报文，桌面可继续使用，重连可恢复文件功能。无法判断报文边界时会断开连接。

## 启动与构建

在仓库根目录使用 Go 1.27.5 运行以下命令。[go.mod](../go.mod) 固定了 NSGo 及其命令行工具的版本。

```sh
go mod download
go tool nsgo doctor
go tool nsgo dev
```

按目标平台选择构建命令。macOS 在本机原生构建。

| 平台 | 构建命令 | 安装包 |
| --- | --- | --- |
| macOS arm64 | `go tool nsgo build -target macos_arm64` | DMG |
| Linux x64、arm64 | `go tool nsgo build -target linux_x64,linux_arm64` | DEB、Arch 包、AppImage |
| Windows x64 | `go tool nsgo build -target windows_x64` | EXE |

应用位于 `dist/FerryVNC-<版本>-<目标>/`。macOS 可打开 `FerryVNC.app`，Linux 可直接运行 `FerryVNC`。安装包和 SHA-256 校验文件位于 `dist/releases/`。当前安装包未做发行签名或公证。

## 发布

[GitHub Actions 工作流](../.github/workflows/ci.yml) 仅在推送标签或手动运行时触发。各平台产物可从当次运行的 **Artifacts** 下载。四个目标均通过测试和构建，且 8 个安装包、AppImage 更新文件及 SHA-256 校验均通过后，工作流会创建 GitHub Release 并上传附件。

- **推送标签** — `v1.2.3`、`1.2.3` 和 `v1.2.3-rc.1` 等版本标签决定构建版本。其他标签沿用 [nsgo.yaml](../nsgo.yaml) 中的版本。预发布版本标记为 **Pre-release**。
- **手动发布** — 在 **Actions → FerryVNC → Run workflow** 选择分支并填写标签。留空时使用 `v` 加项目版本。新标签指向本次构建的提交。直接选择标签运行时，以所选标签为准。
- **重复发布** — 已有同名 Release，或从分支手动发布时标签已存在，工作流会给新标签和安装包版本追加构建号。例如 `v1.2.3-build.42`，同一次运行的第 2 次尝试为 `v1.2.3-build.42.2`。原版本的预发布状态不变。若仍重名或新标签在构建期间被占用，发布停止，保留已有标签和附件。

## 代码与许可

- [internal/rfb](../internal/rfb) 基于 [gen2brain/rfb](https://github.com/gen2brain/rfb/tree/1069be177eafc916f7675afc2f8cff88e43e2dfd)，在本仓库独立维护纯 Go 实现，保留上游测试和 [MIT 许可](../internal/rfb/LICENSE)。客户端不依赖外部 RFB 模块或 LibVNCClient。
- [internal/session](../internal/session) 管理连接、输入和任务队列。[internal/uvft](../internal/uvft) 实现 x11vnc 支持的 UltraVNC File Transfer v2 子集。桌面与文件共用一条连接，按完整报文串行写入。x11vnc 和 LibVNCServer 仅用于服务端互通验证。
- 界面和构建工具使用 [NSGo v0.7.0](https://github.com/nsgo-dev/nsgo/tree/v0.7.0)（Apache-2.0），图标使用内置 Lucide（ISC，部分图标 MIT）。构建目录的 `THIRD_PARTY_NOTICES.txt` 收录依赖声明。
