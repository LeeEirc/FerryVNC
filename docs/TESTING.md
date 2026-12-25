# FerryVNC 测试与验收

本文记录 v0.1.0 在 2026-12-25 的验收结果。测试基于合并提交历史前的本地版本 `e30a9ef`，使用 Go 1.27.5 和 NSGo v0.7.0。所有命令都在仓库根目录执行。参见[启动与构建](GUIDE.md#启动与构建)。

## 待验收清单

完成一项后，记录提交、系统版本、架构、显示后端、测试步骤和实测结果。涉及文件往返时，比较原件、服务端文件和下载件的 SHA-256。

### 桌面与输入

- [ ] 在实体 Retina、高 DPI、分数缩放和多显示器环境下切换全屏、原始比例和适应窗口。开关文件侧栏后点击画面四角、滚动，并将鼠标拖出窗口再释放，确认落点和按键状态正确。
- [ ] 在 macOS、Linux 和 Windows 上按住修饰键切换窗口，再返回远程桌面，确认没有卡键或重复抬键。验证系统组合键，尤其是 macOS 的 Command 组合键。
- [ ] 在 macOS 和 Windows 上用其他应用双向复制中英文和多行文本。手动接收前本机剪贴板应保持不变。对仅支持 Latin-1 的连接，发送中文应得到提示，远端内容应保持不变。
- [ ] 在 Linux arm64 实机运行最新 GTK 包，验证启动、首帧、键鼠、缩放和文件往返。在实际使用的 Wayland 桌面上复测多屏切换、焦点和缩放。

### 文件与平台

- [ ] 在 macOS 和 Windows 通过系统文件对话框取消选择，再多选三个文件上传，其中一个与远端重名。取消应不产生任务，重名文件应保持原内容，其余文件应串行完成。传输时继续操作桌面并收放侧栏。
- [ ] 在 macOS 和 Windows 验证单文件另存、批量选择下载目录及取消。核对中文、空格和逗号文件名，确认不会覆盖已存在的目标。
- [ ] 在 Windows 验证不同盘符和文件被占用时的错误提示、临时文件处理及恢复。实际安装、启动并卸载安装包。
- [ ] 在配有 Go 竞态检测所需 C 工具链的 Windows 环境执行 `go test -race -count=1 ./...`。

### 稳定性与边界

- [ ] 长时间保持连接，循环传输、取消和重连。记录内存、后台任务及打开句柄的变化，检查是否持续增长。
- [ ] 在高延迟、限带宽和断网恢复环境下双向传输 100 MiB 文件。分别记录终端收键和画面回显时间，检查按键与鼠标释放顺序。若丢失改名回执，确认重连仅刷新原目录，不自动重传。
- [ ] 在有足够空间的独立目录中实测接近 4 GiB 的文件往返，单文件最大支持 4,294,967,294 字节。已通过的长度边界测试使用模拟报文。远端改名无法保证并发写入时目标仍为空，请使用单写入者目录。

## 已验证范围

macOS arm64、Linux amd64 和 Windows amd64 的 Go 全量测试、静态检查及文件模块 20 轮测试均已通过。三端 NSGo 默认套件各有 50 项通过、0 项失败，另有 2 项依赖隔离环境的用例单独运行。macOS arm64 和 Linux amd64 已通过竞态检测。Intel Mac 不在本轮验收范围内。

| 客户端 | 构建与启动 | 桌面与文件 |
| --- | --- | --- |
| macOS arm64 | 本机原生构建，应用启动和 DMG 校验通过 | 4K 首帧、缩放、全屏、键鼠及中英文截图通过。六种大小的文件往返与模拟选择器上传下载通过 |
| Linux amd64 | Ubuntu 24.04，GTK 4.14，X11 和无头 Wayland 均已启动 | 七种大小的文件往返通过。两种后端均验证了 4K 传输中回显。X11 另通过原生对话框、全屏及中英文双向剪贴板测试 |
| Linux arm64 | 交叉构建，QEMU 运行核心测试 | arm64 会话程序连接真实 x11vnc，六种大小的文件往返和失败恢复通过 |
| Windows amd64 | 原生构建 exe 与安装包，在 Administrator 交互桌面启动最终程序 | 六种大小的文件往返与模拟选择器通过。另在原生测试窗口显示 4K 桌面并完成 8 MiB 中文文件往返 |

六种大小为 0、1、8191、8192、8193 字节和 1 MiB，第七种为 100 MiB。已核对三份文件哈希，拒绝和取消下载后均能收到下一帧。以下几项有独立验证记录。

- Linux X11 的 GTK 对话框通过取消、多选三项且一项重名、中文另存和批量下载测试。用 xclip 验证了本地 CLIPBOARD 和远端 PRIMARY、CLIPBOARD 的实际内容。
- 对声明 RFB 3.6 且剪贴板能力为 `0x17000001` 的 x11vnc，实测可用普通 CutText 收发 UTF-8，无效 UTF-8 按 Latin-1 解码。其他服务器即使给出相同标志，也可能使用不同字符集。
- Linux 在 4 KiB 的独立 tmpfs 中接收 8192 字节的模拟数据块，实际触发磁盘满。客户端发送 Abort、停用本次文件功能并清理未完成的下载。
- 模拟对端测试覆盖取消排队与出队竞争、改名回执丢失、切换用户后再重连、核对原路径和禁止自动重传。
- 四个构建目录均已核对架构和第三方许可。`dist/releases` 下的 10 项 SHA-256 校验通过。

## 性能数据

### 传输期间的桌面响应

Linux amd64 客户端与 x11vnc 同机运行。远端 xterm 每 75 ms 滚动一次，另一终端聚焦回显。每轮在同一条 RFB 连接上上传和下载各 100 MiB。每格按**上传 / 下载**排列，CPU 和峰值 RSS 按整个客户端测试进程统计，包含 GTK、测试框架和截图。

| 显示和分辨率 | 上传 / 下载耗时 | 终端收键 | 画面回显 | 进程 CPU | 峰值 RSS |
| --- | --- | --- | --- | --- | --- |
| X11 1920 × 1080 | 4.46 / 27.80 s | 39 / 2 ms | 118 / 514 ms | 27% | 218140 KiB |
| X11 3840 × 2160 | 4.26 / 27.81 s | 73 / 2 ms | 178 / 477 ms | 52% | 290812 KiB |
| Wayland 3840 × 2160 | 4.24 / 27.89 s | 333 / 2 ms | 871 / 325 ms | 84% | 202320 KiB |

上表每行是一次测量。1080p 取自最后一次剪贴板调整前，4K 使用本次验收代码。X11 使用 Xvfb，Wayland 使用无头 Cage。两组 4K 测试均在传输结束前看到按键回显，原件、服务端文件和下载件的哈希在各组内一致。

- `terminal` 从 NSGo 发起按键计时，到同机终端读到字符为止。此指标需要 `FERRY_UI_ECHO_LOG`，隔离脚本会自动设置。
- `feedback` 计到客户端检测到画面顶部 400 行发生变化，包含自动化按键调用时间 `dispatch`，不含实体屏幕的刷新时间。
- **收键和回显可能相差一秒以上。** 较早一次 X11 4K 上传测得收键 497 ms、回显 1.55 s。[x11vnc 的文件传输处理](https://github.com/LibVNC/x11vnc/blob/0.9.16/src/screen.c#L4083-L4123) 可能推迟屏幕扫描。单次观测不能作为延迟上限。

### 4K 优化前后对照

在同一台 Ubuntu 24.04 主机上使用 X11、GTK、Cairo 软件渲染和 x11vnc 0.9.16，保持相同的滚动负载和 100 MiB 文件大小。每个版本各跑三次，下表为各指标中位数。机器同时承担了部分构建任务。

| 指标 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 进程峰值 RSS | 799 MiB | 270 MiB |
| 进程 CPU | 91% | 50% |
| 上传中终端收到按键 | 91 ms | 30 ms |
| 下载中终端收到按键 | 31 ms | 8 ms |
| 上传中看到回显区像素变化 | 1160 ms | 1061 ms |
| 下载中看到回显区像素变化 | 317 ms | 196 ms |
| 上传 100 MiB | 3.99 s | 4.03 s |
| 下载 100 MiB | 27.82 s | 28.00 s |

进程峰值 RSS 中位数下降约 66%，优化后三次为 269 至 272 MiB。上传时画面回显仍在 1.00 至 1.13 s 之间。

- 客户端在每个未压缩的 8 KiB 上传块前优先发送待处理输入。启用文件传输并连接 RFB 3.6 时，会尝试将 TCP 发送缓冲设为 32 KiB。实际缓冲受操作系统和隧道影响，高延迟链路上可能降低上传速度。
- 客户端保留完整远端画面，只为变化的图块生成快照，每秒最多提交 30 次。原始比例下只准备可见区域和周围一圈图块，滚动时从本地读取最新像素。

### 上传拥塞与画面转换

在仓库根目录运行以下两项测试，无需 x11vnc。

```sh
go test -v -count=3 -run '^TestInputDuringCongestedUpload$' ./internal/session
go test -run '^$' -bench BenchmarkFrame4K -benchtime=600ms -benchmem .
```

拥塞测试的接收端读完第一个块后暂停 80 ms，随后每 8 ms 读取一个 8 KiB 块。测试检查按键和鼠标的五个事件是否按顺序到达，并记录排在前面的文件数据量和总等待时间。下表为优化前后各三次的中位数。

| 运行环境 | 文件排队量 | 收齐按下、抬起和拖动事件 |
| --- | ---: | ---: |
| macOS arm64 | 760 → 344 KiB | 890 → 384 ms |
| Linux amd64 | 2424 → 176 KiB | 2499 → 182 ms |

在 Apple M2 上把 4K 画面适配到 1120 × 640 的窗口，测得以下单次更新开销。该基准只测 Go 像素转换和快照，不含 NSGo 绘制。分配量与进程峰值 RSS 的统计范围不同。

| 更新范围 | 每次分配 | 每次耗时 |
| --- | ---: | ---: |
| 全帧 | 8.36 MB | 11.3 ms |
| 终端局部滚动 | 0.89 MB | 1.14 ms |
| 光标区域 | 0.15 MB | 0.19 ms |

## 复测方法

### 本地自动化

```sh
go test -count=1 ./...
go vet ./...
go test -count=20 ./internal/uvft
go tool nsgo test
CGO_ENABLED=0 go test -count=1 ./internal/...
CGO_ENABLED=1 go test -race -count=1 ./...
```

最后一条需要原生 C 编译器。命令使用 POSIX shell 语法。未配置隔离环境时，`TestX11VNCRoundTrip` 和 `TestX11VNCDesktop` 会跳过。可单独验证连接重试、取消排队、重连核对、失焦释放和剪贴板协商。

```sh
go test -count=1 -run 'TestConnectRetry|TestFilePanel|TestReviewAfterReconnect|TestDesktopClipboardAndBlur' .
go test -count=1 -run 'TestClipboardWithoutNotify|TestX11VNCClipboard' ./internal/session
```

### Linux 隔离测试

[测试脚本](../scripts/test-x11vnc.sh) 会发送键鼠事件并写入文件。使用一次性 Linux 环境和非特权账号，准备 x11vnc、Xvfb、xauth、xterm、xdotool、openssl 和 coreutils。原生 GTK 测试另需 GTK、dbus-run-session 和 GNU time。脚本创建独立显示、临时口令、聚焦的终端、回环服务和测试目录，退出时清理。

```sh
scripts/test-x11vnc.sh
GDK_BACKEND=x11 GSK_RENDERER=cairo FERRY_UI_LARGE=1 scripts/test-x11vnc.sh
GDK_BACKEND=x11 GSK_RENDERER=cairo FERRY_UI_LARGE=1 FERRY_SCREEN=3840x2160 scripts/test-x11vnc.sh
```

第一条运行七种大小的协议往返和模拟选择器测试。设置 `FERRY_TEST_LARGE=0` 可跳过协议层的 100 MiB 样例。后两条切换到原生 GTK 测试，分别使用 1080p 和 4K 远端画面，固定上传、下载各 100 MiB。每个方向都要求在 5 秒内且任务仍在进行时观察到回显。

### 已有隔离服务

仅对专用测试桌面和可写的临时目录运行。服务端开启 `-ultrafilexfer` 并只监听回环地址，跨机使用已建立的加密隧道。下列地址和路径是示例。客户端口令文件只允许本人读取，内容为测试用明文口令，与服务端 `-rfbauth` 文件格式不同。不要把口令写到命令行或提交到仓库。

```sh
export FERRY_TEST_ADDR=127.0.0.1:5909
export FERRY_TEST_REMOTE_DIR=/tmp/ferry-test
export FERRY_TEST_PASSWORD_FILE="$HOME/.config/ferry-test/client"
FERRY_TEST_REQUIRED=1 go test -v -count=1 -timeout 5m ./internal/session -run '^TestX11VNCRoundTrip$'
```

- 三个连接参数只设置一部分会报错。`FERRY_TEST_REQUIRED=1` 让协议用例在缺少配置时失败。查看输出，确认目标测试实际运行并通过。
- 直连默认测六种大小。设置 `FERRY_TEST_LARGE=1` 加测 100 MiB。设置 `FERRY_TEST_ECHO=1` 时，远端顶部 400 像素内需有聚焦且启用回显的终端。
- 协议测试在远端新建随机子目录。仅当客户端能直接访问服务端同一路径时才设 `FERRY_TEST_SHARED=1` 自动核对三份哈希。否则在服务端对日志中列出的文件运行 `sha256sum`，与客户端结果比较。核对后清理本次测试文件。

### 窗口与文件面板

复用上面的地址和口令文件，另为 `FERRY_UI_DIR` 指定服务端已存在的专用空目录。缺少 `FERRY_UI_ADDR` 时窗口测试跳过，缺少 `FERRY_UI_DIR` 时只测桌面。第一条 Go 命令使用模拟选择器，实际上传再下载 `中文,测试.bin`，复跑前应更换空目录。第二条命令需要已解锁的 macOS 图形会话，用于检查首帧、键鼠、原始比例和文件列表。

```sh
export FERRY_UI_ADDR="$FERRY_TEST_ADDR" FERRY_UI_DIR=/tmp/ferry-ui-test
go test -v -count=1 -run '^TestX11VNCDesktop$' .
go tool nsgo test -target macos -activate -run TestX11VNCDesktop \
  -env FERRY_UI_ADDR="$FERRY_UI_ADDR" -env FERRY_UI_DIR="$FERRY_UI_DIR" \
  -env FERRY_TEST_PASSWORD_FILE="$FERRY_TEST_PASSWORD_FILE"
```

在已登录的 Linux Wayland 会话中，保留 `WAYLAND_DISPLAY` 和 `XDG_RUNTIME_DIR`，复用上面的 `FERRY_UI_ADDR`、`FERRY_UI_DIR` 和口令文件。

```sh
env -u DISPLAY GDK_BACKEND=wayland go tool nsgo test -target linux \
  -run TestX11VNCDesktop -timeout 5m \
  -env FERRY_UI_ADDR="$FERRY_UI_ADDR" -env FERRY_UI_DIR="$FERRY_UI_DIR" \
  -env FERRY_TEST_PASSWORD_FILE="$FERRY_TEST_PASSWORD_FILE"
```

原生窗口命令默认只查看目录。在命令末尾追加 `-env FERRY_UI_LARGE=1` 可测试 100 MiB 往返。请在独立远端显示的顶部 400 像素内聚焦一个回显终端，并在核对哈希后清理远端随机文件。Windows 原生界面测试应在已登录的交互桌面进行，SSH 后台会话无法可靠捕获窗口像素。
