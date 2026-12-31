# FerryVNC 测试与验收

本文记录 2026-12-25 至 30 日的验收结果。近期改动见 [Apple 高性能屏幕共享](#apple-高性能屏幕共享)、[独立下载期间的桌面更新](#独立下载期间的桌面更新)、[设备编辑、快速连接与窗口焦点](#设备编辑快速连接与窗口焦点)、[会话重连与文件面板](#会话重连与文件面板)、[WebSocket 与 KasmVNC](#websocket-与-kasmvnc)、[画面编码与更新调度](#画面编码与更新调度)、[认证、协议诊断与 UltraVNC 多屏](#认证协议诊断与-ultravnc-多屏)、[加密会话与显示器](#加密会话与显示器)、[UltraVNC 兼容性](#ultravnc-兼容性)、[隐藏目录和超大目录](#隐藏目录和超大目录)、[会话与文件操作回归](#会话与文件操作回归)、[Shift 输入](#shift-输入)和[上传写入阻塞与画面回显](#上传写入阻塞与画面回显)。v0.1.0 初测基于合并历史前的本地版本 `e30a9ef`，后续[文件压缩对照](#文件压缩对照)和[独立下载对照](#独立下载对照)单独标注版本。使用 Go 1.27.5，12 月 28 日及之前使用 NSGo v0.7.0。所有命令都在仓库根目录执行。参见[启动与构建](GUIDE.md#启动与构建)。

## Apple 高性能屏幕共享

2026-12-30，macOS arm64。FerryVNC 根据 [iShareScreen 的协议说明](https://github.com/renegadelink/iShareScreen/blob/9ab40d3a3151524f954cff9d6239d891197c1705/docs/apple_vnc_rfc.md) 和 [Swipt 的互通行为](https://github.com/swipt-automation/swipt/tree/ac88fcf6d46d5c207829d41defa9fcd0dcc90e50/internal/rfb) 独立实现客户端。测试用独立进程运行 Swipt 服务端，适配器提供自行生成的测试图和静音包。FerryVNC 不依赖这两个项目。以下结果仅覆盖本机回环，未与远端 Mac 的内置屏幕共享服务互通，也未验证实体屏幕变化、真实桌面帧率或音画同步。

| 场景 | 检查结果 |
| --- | --- |
| RFB 3.889、Type 36、加密控制和 SRTP | 带竞态检测的一轮约 38.3 秒，解出 1,100 帧 HEVC，音频队列接收 3,436 个包。核对末帧 128 × 64 全部像素，服务端收到了键盘和指针事件 |
| 1920 × 1080 动态画面 | 用本机测试版随附的 FFmpeg 解码 4:4:4 码流。从首帧到第 120 帧 3.96 秒，中心色块红、蓝各 60 帧，音频 398 包。仅测回环收流和解码 |
| 不提供声音 | 解出 45 帧，音频包计数为零，画面和输入正常 |
| 已登录但没有视频首帧 | 非竞态构建约 5.1 秒后自动重连，模拟标准对端确认 3.8 和 Type 30，客户端读到预期的 Raw 像素。模拟器核对标准认证报文格式，Type 30 凭据内容另由 `TestAppleLoginWireFormat` 验证 |
| 标准 3.8、缺少 Type 36 或禁用 HEVC | TCP 回环收到标准像素，普通 3.8 直接复用首条连接。严格 TLS 不启用 Apple 模式，SRP 认证错误不重试 |
| 原生窗口 | 核对实际画布尺寸与红色像素，连接信息显示 Apple SRP、HEVC、SRTP 和 AAC-ELD，窗口键鼠事件送达独立服务端 |
| 音频输出 | macOS 离线解出 480 帧双声道 PCM，只有左声道有测试信号。向默认设备送入静音帧，两轮均回收全部 8 个缓冲区 |
| 媒体单测 | HEVC 4:2:0 和 4:4:4、四个分带共享参考帧、分片重组、序号回绕、NACK 补包、切换分辨率和密钥、丢弃未通过校验的媒体包 |

### 分辨率与帧率的离线码率对照

[带宽问答](QA.md)中的数据来自 FFmpeg 7.1 和 libx265。用 `testsrc2` 分别在 720p、1080p、1440p 和 2160p 下生成 4 秒动画，每种分辨率取 15、30、60 FPS。每秒一个关键帧，固定 CRF 24，不设码率上限。每组核对输出帧数，平均码率按输出字节数 × 8 ÷ 4 ÷ 1,000,000 换算成 Mbps。此测试只比较 HEVC 码流大小，未连接远端 Mac，也未经过 FerryVNC 的媒体协商或网络传输。

以 1080p、30 FPS 为例，下面的命令输出 7,586,725 字节。把 `-vf 'loop=loop=-1:size=1:start=0'` 加在 `-frames:v` 前，重复编码第一帧，输出 684,823 字节。两者都编码了 120 帧。不同编码器版本和设置会影响结果。

```sh
size=1920x1080
fps=30
ffmpeg -nostdin -hide_banner -loglevel error -f lavfi -i "testsrc2=size=${size}:rate=${fps}" \
  -frames:v "$((fps * 4))" -pix_fmt yuv444p -c:v libx265 -tune zerolatency -preset ultrafast -crf 24 \
  -x265-params "aud=1:keyint=${fps}:min-keyint=${fps}:scenecut=0:repeat-headers=1:pools=4:frame-threads=1:info=0:log-level=error" \
  -f hevc pipe:1 | wc -c
```

### 播放控制、音画同步与弱网恢复

2026-12-30，在 macOS arm64、Windows Server 2019 x64（tinkertest）和 Linux x64 上运行独立 Swipt 回环服务。Windows 使用 Go 1.27.5 和 NSGo 0.8.0 在目标机原生构建。三端原生窗口均操作了音量滑块、静音和硬解开关，核对会话状态并验证双屏分窗。标准 VNC 会话不显示音频菜单。

| 场景 | 结果 |
| --- | --- |
| 乱序、延迟和持续丢包 | 三端均解出 315 帧，在第 55 次更新时观察到弱网状态，随后自动恢复。各记录 13 个未补回的包、1 个补回、1 个迟到和 14 次 NACK。补包等待峰值 100 ms，结束时 macOS 31.2 ms、Windows 28.8 ms、Linux 29.6 ms |
| 同步时钟 | 三端均取得音视频共同的 RTCP 发送时钟。单测模拟 200 秒、±100 ppm 的时钟漂移，音频调度偏差在 3 ms 内。该值不含声卡和显示器延迟。未在远端 Mac 上测量实际口型同步 |
| 1080p HEVC 动态画面 | 三端都解出红、蓝画面各 60 帧。从首帧到第 120 帧，macOS 为 3.90 秒、Windows 为 4.97 秒、Linux 为 3.96 秒 |
| 硬解切换 | macOS 的 H.264 和 HEVC 在同一个解码器实例上均完成软件 → VideoToolbox → 软件 → VideoToolbox 切换。Windows 和 Linux 测试机没有可用的硬解设备，验证了软件回退 |
| 音量与设备恢复 | macOS 读取系统音频队列的增益，核对 100% → 37% → 静音 → 37%。Linux 在虚拟输出录回的左声道均方根依次为 2606.63、1303.09、0、2606.63，对应 100%、50%、静音、100%，右声道始终为零。第 8 秒关闭隔离的 PulseAudio 服务，第 10 秒重启，10.06 秒恢复提交，15 秒累计提交 1,103 包 |
| 无音频设备 | Windows 测试会话无默认音频输出。验证 AAC 离线解码、不可用提示、画面和输入，未实测实体音频设备切换。另在 Wine 11 模拟 WASAPI 默认输出变化和恢复。Windows 和 Linux 均启动打包后的应用，核对双屏协商和随包动态库 |

准备好 FFmpeg 和本节开头指定的 Swipt 源码后，在 Apple 芯片 Mac 上执行以下命令即可复现弱网测试。

```sh
CGO_ENABLED=0 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 \
  FERRY_LAB_IMPAIRED=1 scripts/apple-lab/run.sh /path/to/swipt
```

在 macOS 上另用 `GOFLAGS=-race` 替换上述 `CGO_ENABLED=0` 运行弱网用例。收流过程中切到静音、50% 音量和软件解码，再恢复原设置。实际解出 315 帧，结束时使用 VideoToolbox，音频设备接收 1,085 包，未报告数据竞争。

弱网判定使用连续的一秒采样窗口。连续两个窗口中视频未补回比例达到 2% 或抖动达到 20 ms 时进入弱网状态。连续四个窗口中未补回比例低于 0.5% 且抖动不超过 8 ms 时恢复。测试覆盖本地显示限帧和重新协商的请求参数，未测远端 Mac 的实际码率变化。

Linux 的 `TestVirtualVolumeRecovery` 需在独立的 PulseAudio 虚拟输出上指定 `FERRY_TEST_VIRTUAL_RECOVERY=1`，从外部录制该输出并在第 8 秒停止、第 10 秒重启测试服务。当前会话音频计数统计成功提交给输出设备的包，无法据此判断实际发声时间。

### 三端音频与硬件解码

2026-12-30，使用桌面测试包中的原生库复测。三台机器都运行独立 Swipt 回环服务，动态样本为 1920 × 1080、8 位 HEVC 4:4:4。下表耗时从首帧到第 120 帧，包含服务端限速、传输和客户端解码。三端的中心色块均为红、蓝各 60 帧，均通过单屏、双屏窗口和无首帧回退测试。

| 客户端 | 视频 | 音频 |
| --- | --- | --- |
| macOS arm64 | VideoToolbox 3.86 秒，强制软件解码 3.97 秒。H.264 和 HEVC 4:2:0 返回 NV12，HEVC 4:4:4 返回 NV24，均核对硬件表面和下载像素 | 两轮动态会话分别接收 398 包。系统音频队列通过离线左声道解码和默认设备静音播放 |
| Windows Server 2019 x64 | 在 Windows 上用 Go 1.27.5 和 NSGo 0.8.0 构建。VMware 虚拟显卡未提供可用的 D3D11VA 解码，回退软件耗时 5.23 秒 | FDK-AAC 离线解码通过。WASAPI 未找到默认输出，界面提示本机音频不可用，画面与输入正常。另在 Wine 11 下通过 WASAPI 共享模式写入两轮 300 ms 静音 |
| Linux x64 | Ubuntu 26.04 隔离环境没有 GPU 渲染节点，VA-API 回退软件耗时 4.04 秒。移走加速库后，独立软件库也能解码 H.264 和 HEVC | 动态会话接收 409 包。打包程序在 PulseAudio 建立 48 kHz 双声道流。另向虚拟输出投送 100 个左声道测试包，录回左声道有信号、右声道为零。关闭音频服务连接后仍能显示 45 帧并交互 |

Windows 和 Linux 各自用包内 FDK-AAC 解出左声道与静音样本，每包 480 帧。上表记录的是加入设备恢复机制之前送入播放队列的包数。未验证 Windows 实体音频设备、PipeWire 原生环境、D3D11VA 和 VA-API 的实体显卡解码，也未连接远端 Mac 的内置屏幕共享服务。Linux arm64 仅交叉编译。

在本机 Mac 对同一份 1080p 生成样本各解码两轮，每轮 120 帧，计算解码、下载和 BGRX 转换的单帧均值。HEVC 4:4:4 硬件约 6.0–7.0 ms，软件约 8.3–8.4 ms。H.264 Baseline 硬件约 2.8–2.9 ms，软件约 2.2 ms。另用临时测试在第 18 帧前关闭硬件解码器，H.264 和 HEVC 均切换到软件解码，余下帧的中心像素全部符合预期。长时间没有独立关键帧或缓存超出限制时，仍可能需要新的关键帧。

用 `scripts/test-decoders.sh <应用目录>` 验证随包解码库。macOS 设置 `FERRY_REQUIRE_VIDEOTOOLBOX=1` 可要求真实硬件帧。Windows 或 Linux 设置 `FERRY_REQUIRE_HWACCEL=1` 可要求 H.264 和 HEVC 4:2:0 均硬解。使用 `scripts/apple-lab/run.sh` 测试时，`FERRY_LAB_DECODER` 可指定预期后端。Windows 和 Linux 可将 `go test -c ./internal/session` 生成的测试程序与原生库放在同一临时目录，通过 `FERRY_LAB_VIEWER` 指定程序的绝对路径。无默认音频输出时设置 `FERRY_TEST_NO_AUDIO_DEVICE=1` 验证不可用提示。

### 双屏和多屏独立窗口

Swipt 测试端原本只提供单屏。双屏用例仅在临时副本中适配显示器声明和布局回复。测试端读取加密通道中的 `0x1d` 请求，核对两台显示器的尺寸和模式，再通过 `1105` 返回两块 128 × 64 的屏幕。HEVC 测试图左红右蓝。客户端逐像素比对完整桌面，窗口测试另行核对分窗后的两个画布、右屏点击和按键，以及关闭副窗口后的合并画面。这项测试无法确认真实 Mac 是否接受相同的显示器请求。

标准 VNC 回环用例使用 `ExtendedDesktopSize`，验证切换屏幕位置后按 ID 映射鼠标、移除屏幕、三屏只读分窗、合并及断开清理。UltraVNC 只报告屏幕数量时，验证远端切换命令。

2026-12-30 在两端分别运行本机回环测试。Windows 端用 Go 1.27.5 和 NSGo 0.8.0 在 Windows Server 2019 x64 上从源码构建，使用打包目录中的原生库。另用实际打包的 `FerryVNC.exe` 连接双屏对端，确认从程序目录加载三个 FFmpeg 库、完成双屏协商并持续收流，关闭会话窗口后进程退出码为 0。Windows SSH 隔离会话设置 `FERRY_LAB_NO_SCREENSHOTS=1`，跳过系统截图，保留原生窗口的画布像素检查与键鼠操作。

| 环境 | 实测结果 |
| --- | --- |
| macOS arm64 | 解出 45 帧双屏 HEVC，收到 147 个音频包。原生双窗口分别显示红、蓝，右屏中心点击坐标为 (192, 32)，关闭副窗口后恢复整幅画面 |
| Windows Server 2019 x64 | 独立测试端确认 Type 36 双屏请求，客户端解出 45 帧，右屏中心点击为 (192, 32)。分别连接有音频和无音频的对端，均能继续显示视频，客户端未播放音频 |
| Windows 单屏动态画面 | 1920 × 1080 的 HEVC 测试图从首帧到第 120 帧用时 6.60 秒，中心红、蓝各 60 帧。与编译同时运行时曾超过 12 秒限时，停止编译后两轮通过。这是回环接收和解码耗时，不代表实际桌面刷新率 |
| Windows 回退 | 未收到 HEVC 首帧时，5.61 秒后通过标准 RFB 3.8 和 Type 30 读到预期像素 |
| 通用分窗 | macOS 与 Windows 原生窗口均通过双屏重排、只读三屏和关闭清理测试。模拟剪贴板验证同一会话内副屏同步，以及主窗口最小化后其他会话的冲突提示。Linux amd64 和 arm64 仅交叉编译 |

在仓库根目录执行以下命令。互通脚本要求单独的 Swipt 工作树，本次使用 `ac88fcf6d46d5c207829d41defa9fcd0dcc90e50`。脚本将所需文件复制到临时目录，再编译[测试适配器](../scripts/apple-lab/peer.go)。测试服务仅监听 127.0.0.1，使用临时随机密码，退出时清理临时目录和服务端进程。Go 首次构建可能需要下载模块。窗口测试使用本机安装的 FFmpeg。动态、双屏和分辨率切换测试还需带 libx265 的 FFmpeg 命令行工具，双屏测试另需 Python 3。

```sh
go test -race -count=1 ./internal/apple/... ./internal/h264 ./internal/rfb ./internal/session ./internal/app
CGO_ENABLED=0 go test -tags no_h264 -count=1 ./internal/rfb ./internal/session
FERRY_TEST_AUDIO_DEVICE=1 go test -v -count=1 ./internal/apple/sound
scripts/build-ffmpeg.sh macos_arm64
swipt=/path/to/swipt
CGO_ENABLED=0 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
GOFLAGS=-race FERRY_LAB_LONG=1 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
CGO_ENABLED=0 FERRY_LAB_RECOVERY=1 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
CGO_ENABLED=0 FERRY_LAB_LOSS=1 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
CGO_ENABLED=0 FERRY_LAB_MOTION=1 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
FERRY_LAB_UI=1 scripts/apple-lab/run.sh "$swipt"
CGO_ENABLED=0 FERRY_LAB_DUAL=1 FERRY_LAB_FRAMEWORKS=build/ffmpeg/macos_arm64 scripts/apple-lab/run.sh "$swipt"
FERRY_LAB_UI=1 FERRY_LAB_DUAL=1 scripts/apple-lab/run.sh "$swipt"
go tool nsgo test -target macos -count=1 -run '^Test(IndependentMonitor.*|MonitorSwitch|UltraMonitorMenu)$' ./internal/ui/desktop
```

### 编码回退与媒体恢复

`FERRY_LAB_RECOVERY=1` 在独立 Swipt 对端上依次验证以下场景。剪贴板使用合成文本，测试不会读取或写入系统剪贴板。

- `clipboard` 发送中文和表情，主动获取不同的回复，订阅远端变更，再取消订阅并手动读取。
- `resize` 从带音轨的 128 × 64 红色画面切换到无音轨的 96 × 64 蓝色画面。确认音轨状态随协商更新，此后停止推帧，静止超过 5 秒仍保持连接。
- `resize-timeout` 和 `resize-no-frame` 分别模拟重新协商未收到答复和答复后没有视频。断言超时可被重连策略识别，未开启自动重连时不复用连接参数。启用后按规定等待并重新连接，验证收到加密 HEVC 画面。后一种场景还检查是否多次请求关键帧。

`FERRY_LAB_LOSS=1` 单独验证 HEVC 丢包恢复。对端发出首帧后丢弃第一个 P 帧，忽略第一次补救请求，继续发送依赖前帧的画面，直到收到第二次请求才补发关键帧。客户端全程不手动刷新。测试检查解码帧数、像素和反馈计数，确保画面恢复后不再周期性请求关键帧。生成测试码流需要带 libx265 的 FFmpeg。

两个回归用例也可在没有独立对端的情况下运行。`TestKeyframeRetryAfterLoss` 使用虚拟时钟检查限频、重试、旧解码器回调和手动刷新。`TestIndependentMonitorFirstFrame` 通过回环 RFB 仅发送双屏布局，在独立副窗口点击并按键，检查首帧前无输入消息、显示像素后同一窗口能正常发送点击和按键。

```sh
go test -count=5 -run '^Test(KeyframeRetryAfterLoss|IndependentMonitorFirstFrame)$' ./internal/apple/media ./internal/ui/desktop
```

以下回归可单独执行。下载和画面设置用例需要可加载的 FFmpeg，请检查日志中的跳过项。模拟的 UltraVNC 对端在下载期间分别发送真实 H.264 4:4:4 帧和超出宽度限制的桌面更新。两个用例都检查原连接能否正确处理在途视频、收齐文件并显示常规编码画面。显卡丢失和 KasmVNC 回退使用模拟解码器。

针对预设 H.264 且初始桌面过大的情况，`TestVideoH264ResizeDuringDownload/oversized_at_login` 分别在首帧前和首帧后缩小桌面。检查客户端能否在同一连接中恢复 H.264、收齐下载文件，并在用户改选 Raw 时保留新选择。

媒体端口测试覆盖默认端口协商、切屏和仅变更音频端口。未启用音频后端时，`TestPendingMediaPorts/video_only_default` 和 `video_only_resize` 要求客户端接受原视频答复，继续使用原协商的密钥。用真实回环 UDP 检查新端口的加密音视频收发和反馈，使用虚拟时钟验证连续变更不会延长恢复期限。

```sh
go test -v -count=1 -run 'Test(VideoH264(Fallback|Resize)DuringDownload|H264DesktopLimits|H264ContextBudget|AVCDeviceLossAfterHistoryEviction|KasmDecoderFallback|AVCFailureRequiresCompletePayloadAndLocalError|SessionDisplayH264Fallback)$' ./internal/session ./internal/h264 ./internal/rfb ./internal/ui/desktop
go test -race -count=5 -run 'Test(PendingMediaPorts|PendingPortDeadline|AudioReceiveRecovery|AudioRetryBackoff|Reconfigure.*|Clipboard.*|FetchClipboard|VideoReportMedia|VideoReportDecoderFallback)$' ./internal/apple/media ./internal/apple/control ./internal/ui/desktop
```

2026-12-31 在 macOS arm64 和 Windows Server 2019 x64 上，上述四个独立对端场景均通过。两种超时场景都在切换后约 5 秒触发，重新登录后收到加密 HEVC 画面。两端也都通过了 H.264 回退期间的同连接下载测试。此次未连接运行 Apple 屏幕共享服务的实体 Mac。

- macOS 使用随包 FFmpeg 验证 VideoToolbox 与软解切换、单屏和双屏窗口，并通过系统音频设备的静音样本测试。
- Windows 虚拟机通过 31 项专项测试，包括 AAC 离线解码和无默认音频设备时继续播放视频。打包程序连接双屏、加载随包解码库并正常退出。使用 FFmpeg 软件解码，未验证实体显卡或扬声器。
- Windows 弱网回环测试与编译并行时，有一轮在第 315 帧仍处于降级状态。编译结束后按相同条件连续两轮通过，补包等待由 100 毫秒降至约 33 和 31 毫秒。端点负载产生的抖动也会影响此项结果。

同日复测时，macOS arm64 和 Windows x64 都通过了新增的六项随包回归。在两个系统的原生窗口中改变分辨率，未发送 H.264 请求的会话缩小后可重新选择。已经回退的会话保持停用，重连后恢复 H.264、帧率和硬解偏好。两端也都在回环 UDP 上验证了协商中的端口变更。

macOS 另用真实 AVC 码流验证从 3840 × 2160 切换至 4096 × 2160。仅重置新区域时保留的旧参考帧使总面积超限，连接回退到常规编码。重置全部上下文时可以继续解码 H.264。切换至 7680 × 4320 时也能回退并保持连接。

macOS arm64 和 Windows x64 还用 TCP 回环模拟了初始桌面为 7680 × 4320 的会话。客户端先请求 Tight，收到 3840 × 2160 的分辨率更新后在同一连接上改为请求 H.264。两端各运行两轮，均正确解码 4K 测试帧，左上、中心和右下的像素校验通过。

2026-12-31 的丢包与分窗复测中，macOS arm64 使用 VideoToolbox，Windows Server 2019 x64（tinkertest）使用 FFmpeg 软件解码。两端各连续三轮通过 `loss`，每轮仅发出启动、丢包补救和重试共三次关键帧请求，解出 45 帧，末帧 8,192 个像素全部符合预期。两端原生副窗口在等待首帧时均未发送键鼠消息，显示画面后点击和输入正常。另用 Windows 安装包对应的主程序连接回环对端，确认恢复后停止重试，双屏会话也能正常关闭。此次未连接实体 Mac 的内置屏幕共享服务。

## 首帧与会话内画面设置

2026-12-30 在 macOS arm64 上用同一回环服务发送 2 × 2 首帧。第二条连接接受 TCP 后不发握手时，`157021e` 从发帧到 NSGo 模拟窗口出现像素约需 5.0 秒，改为后台登录后本次约 1.2 毫秒。该记录用于确认事件顺序，未测量启动、物理显示和公网延迟。自动化用例要求在辅助连接仍未响应时看到画面并完成按键收发。

原生 Mac 窗口验证了辅助连接中断后的回退、桌面被第二次登录挤下线后的单连接重试、会话内更改编码和帧率、取消与重连。测试服务端检查同一连接收到的编码偏好以及自动重连后的第一组编码请求。

独立下载的拨号和握手分别验证。第二次拨号尚未接通时关闭已显示首帧的桌面，保留原始 EOF 和自动重连机会。第二条连接已进入握手时，桌面被断开会提示检查多连接设置，桌面协议错误仍显示原始原因。

```sh
go test -race -run '^Test(DesktopDisconnectBeforeDownloadDial|DesktopProtocolErrorDuringDownloadHandshake|DownloadDuringAuxiliaryLogin|SeparateDownloadDialFailure|UsernamePromptOnDesktopOnly)$' ./internal/session
go tool nsgo test -target macos -count=1 -run '^Test(SessionDisplay.*|FirstFrameWhileDownloadConnecting|FirstFrameDisplacedByDownload|FrameModeMenu|DisplayFirstFrameAndReconnect|H264SessionWindow)$' ./internal/ui/desktop
```

## 文件拖放、限速和任务恢复

2026-12-30 在 macOS arm64 上用 TCP 回环服务测试。每次传输 256 KiB 随机数据，按 8 KiB 分块，逐字节比对上传和下载内容。下表为一次本机测量，单位均为 KiB/s。上传从允许写入计时到收到文件结束报文，下载从客户端确认文件头计时到本机文件提交成功。结果包含调度和文件处理时间，不能据此估计公网吞吐量。

| 设置上限 | 上传 | 共用桌面连接下载 | 独立下载 |
| ---: | ---: | ---: | ---: |
| 64 | 63.86 | 63.97 | 63.95 |
| 256 | 253.58 | 255.22 | 255.36 |
| 1024 | 996.79 | 1015.32 | 969.94 |

模拟时钟另行核对压缩后计量、动态解除限速、取消和连接回退。在 1 KiB/s 的上传上限下，8 KiB 块等待 8 秒，期间桌面仍可收发按键和画面。独立下载取消后，下一次共用连接下载不会继承上一项的等待时间。

无窗口测试通过 NSGo 的 `DropFiles` 分发文件和文件夹。NSGo 0.8.0 的原生测试宿主不提供该操作，Mac 窗口测试在界面线程调用实际面板的拖放回调，再通过原生按钮取消、确认、上传和创建目录。未覆盖从 Finder 拖动鼠标的过程。恢复测试检查中断、排队、切换用户名、主动取消、改名回执丢失、部分文件夹改名以及两个窗口处理同一记录的情况。

单文件回归用例在拖放预览后、本机预检与远端目录返回之间、目录返回与下载文件头之间改变源文件大小。核对上传未创建远端临时文件、下载未写入最终文件且清理了本机临时文件，并分别检查 x11vnc 和 WinVNC 的拒收应答。另用两个文件模拟下载目录时仅独立连接断开，检查已完成文件保留、未完成文件清理。界面用例分别验证在当前桌面恢复和稍后自动重连再恢复，两种方式都要求换用新目录，成功后不再提示旧任务。

```sh
go test -race -count=1 -run '^Test(.*Limit.*|Recover.*|Drop.*|Interrupted.*|DownloadReviewedSize|AuxiliaryDownloadNotRecoverable|ReviewAfterReconnect|CanceledUploadReviewAfterReconnect)$' ./internal/uvft ./internal/session ./internal/ui/desktop
go tool nsgo test -target macos -count=1 -run '^Test(DropUpload|DropUploadSizeChanged|DropInvalidBatchAndDraft|TransferLimitDialog|ApplyLimitDuringDownload|RecoverInterruptedDownload|RecoverAuxiliaryFolder.*|InterruptedDownloadReminder|RecoveryStaleWindow)$' ./internal/ui/desktop
```

## 独立下载期间的桌面更新

2026-12-30，以 `4c11692` 为基线，在 Ubuntu 24.04 x64、x11vnc 0.9.16、GTK/X11 和两个 Xvfb 显示上测试。远端终端位于画面上方，另一个终端在下方每 75 毫秒滚动一次。每轮上传、下载同一份 100 MiB 随机文件。输入回显从按键触发计至客户端收到的画面上方 400 行像素变化，不含实体屏幕延迟。

[x11vnc 测速](https://github.com/LibVNC/x11vnc/blob/0.9.16/src/rates.c#L474-L614)时会标记左上角 16 × 16 区域。若按键后先收到排队的滚动更新，紧接着只收到这块测速区域，客户端继续使用原按键的 550 毫秒期限。普通桌面更新仍会取消等待。没有输入时，单独收到测速区域不会发起请求。

在独立下载开始后的前 7 秒，临时记录主连接上带像素的更新，包含测速区域。未注入延迟时，基线三轮中相邻更新的最长间隔分别为 747、5535、5536 毫秒，改动后三轮为 670、547、546 毫秒。基线后两轮恰好在停顿前看到了按键回显，仅检查单次按键会漏掉后续停顿。

另一次对照试验临时延后 300 毫秒处理下载时的第一个测速区域。基线终端在约 10 毫秒收到按键，客户端等待 5 秒仍未观察到回显。改动后两轮通过，下载时回显分别约为 182 和 1153 毫秒。这些数据用于复现事件顺序，不能据此估计实际网络下的延迟分布。

下面的 Go 测试使用模拟时钟检查测速区域、正常更新、重复请求和短时传输进度。界面测试核对两条连接的速率、合计速率及独立下载断开后的回退提示。最后一条命令在隔离的 Linux 测试环境中通过原生窗口验证，不需要注入延迟。

```sh
go test -count=1 -run 'TestDownload(ProbeWhileMeasuring|RateProbe|ProbeRetired|ProgressAfterBurst)|TestTrafficIncludesSeparateDownload' ./internal/session
go test -count=1 -run '^TestSeparateDownloadMetrics$' ./internal/ui/desktop
GDK_BACKEND=x11 GSK_RENDERER=cairo FERRY_UI_LARGE=1 FERRY_TEST_SEPARATE_DOWNLOADS=1 scripts/test-x11vnc.sh
```

## 设备画面偏好

2026-12-29，macOS arm64、NSGo v0.8.0。原生窗口在内存设备库中保存、查看、编辑和清除画面偏好。回环 RFB 服务端核对首次请求的 ZRLE、流畅画质和备用编码。临时切换到省流后，自动重连保留省流，手动登录恢复流畅。两次重连的菜单均保持 24 FPS 上限。

Go 测试覆盖旧设备 JSON、凭据和传输记录关联、命令行逐项覆盖与重置、链接参数隔离、自动调节和请求节奏。使用模拟时钟验证支持连续推送的服务端在指定 24 FPS 后仍按间隔收到拉取请求。

```sh
go test -count=1 ./internal/app ./internal/display ./internal/launch ./internal/session
go tool nsgo test -target macos -count=1 -run '^(TestDisplayDevice|TestDisplayFirstFrameAndReconnect|TestDisplayDraftReset|TestFrameModeMenu|TestWebSocketForm|TestKasmVNCForm)$' ./internal/ui/desktop
```

## 随包视频解码器

2026-12-29，在 Apple M2 上用 NSGo v0.8.0 构建 macOS arm64 安装包。只读挂载 DMG，核对主程序的 `CGO_ENABLED=0`、第三方声明和动态库依赖。FFmpeg 8.1.4 的三个动态库合计约 3.3 MiB，只依赖同目录的库和 macOS 系统库。

将包内库复制到与应用相同的目录结构，使用 `DYLD_PRINT_LIBRARIES=1` 确认解码测试和原生会话窗口从 `Contents/Frameworks` 加载三份库。H.264 参考帧、单次多帧、奇数尺寸裁剪、Open H.264 和 KasmVNC 回环测试通过。逐一移走每份库，要求使用包内库的自检均失败，普通加载器仍可使用本机安装的 FFmpeg。此轮只验证 Mac 客户端。

未签名和临时签名的 DMG 均通过自检。解压发布流程生成的 FFmpeg 源码附件，禁止构建脚本下载后重新编译，三个动态库与签名前的 SHA-256 一致。使用包内库运行 `BenchmarkDecodeH264`，每组预热后解码 60 帧，取三组单帧平均耗时的中位数。720p 为 0.98 ms，1080p 为 2.09 ms，3840 × 2160 为 8.38 ms，仅包含解析、软件解码和 BGRX 转换。

在构建主机复测时，将 NSGo 的应用输出目录传给[解码自检](../scripts/test-decoders.sh)。脚本在临时目录中测试随包解码库，避免改动已签名的应用。发布前还会逐项检查大桌面、累计像素上限、KasmVNC 回退、两种下载中回退和会话设置，共六项。缺少用例或跳过任一项都会阻止发布。Linux 还会在仅保留软件解码库时重复这些检查。Windows 需要完整的随包 DLL，包括 `avutil-60.dll` 依赖的 `libwinpthread-1.dll`。以下命令使用 `nsgo.yaml` 中的默认版本。

```sh
scripts/build.sh macos_arm64
scripts/test-decoders.sh dist/FerryVNC-0.1.0-macos_arm64
CGO_ENABLED=0 go test -count=1 -tags no_h264 ./internal/h264 ./internal/rfb ./internal/session
```

### Windows 历史版本补签自检

2026-12-31，在 Windows Server 2019 x64 上开启 `core.autocrlf=true`，从对应标签归档源码并解出校验过 SHA-256 的原发布安装包。使用带 `-build.42.2` 后缀的版本名调用[补签自检](../scripts/test-windows-release.sh)。rc.1 通过 TurboJPEG 测试，rc.2、rc.3 另通过 GnuTLS 测试，rc.4、rc.8 还通过随包 FFmpeg 解码测试。此次未调用签名服务。

rc.2、rc.3 的脚本在默认归档时带 CRLF，本次使用的 Git Bash 可以读取，macOS Bash 执行其中的 `set -euo pipefail` 会报错。使用 `git -c core.autocrlf=false archive` 后，两个版本的脚本都保留了 LF，两个环境均能解析。

## H.264 视频与编码回退

### 自动选择编码

2026-12-30，macOS arm64 客户端使用安装包内的 FFmpeg 动态库，画面模式、首选编码和帧率上限都设为自动。依次连接同一个 1208 × 987 远端桌面的两个入口，在 800 × 520 的临时窗口以每秒 22 帧的目标速率改变色块。第一段使用 7 像素色块，持续 12 秒，第二段使用 32 像素色块，持续 10 秒。每段结束后静止 7 秒。

| 入口 | 实测结果 |
| --- | --- |
| x11vnc + LibVNCServer `583c971`，直连 X509VNC | 验证证书后收到包含编码 50 的列表，首帧为无损 Tight。第一段从 Tight 切到 H.264，分别测得 6.83 和 9.80 FPS，单次更新平均从 64,253 字节降到 19,717 字节。静止后切回无损 Tight。第二段 H.264 帧率更低且每次更新更大，试用约 2 秒后自动退回 Tight。 |
| TigerVNC，SSH 转发内使用 TLSVNC | 未返回编码列表。第一段只试用一次，约 2 秒后撤销视频偏好。第二段没有再次试用。两段实际收到的都是 Tight，连续更新保持开启。 |

两条连接均未中断，每段静止结束时未修复的有损区域均为空。测试复用桌面渲染循环，同步执行界面回调。上表按只含一种实际编码的非空整段采样窗口统计，排除切换时的混合窗口。帧率不含 macOS 窗口合成耗时，两个入口的传输路径和更新方式不同。

```sh
go test -count=1 -run '^Test(AutoVideo.*|VideoAutoH264|SupportedEncodings|InvalidSupportedEncodings)$' ./internal/display ./internal/rfb ./internal/session
```

### 手动指定视频编码

2026-12-29，Mac 客户端使用 Apple M2、macOS arm64、NSGo v0.8.0 和 FFmpeg 7.1。服务端运行在独立的 Linux amd64 Docker 测试机，通过 SSH 转发回环端口。WSS 连接校验实验 CA 和主机名。复现方法见 [Open H.264 测试](../scripts/webvnc-lab/README.md#标准-open-h264-测试) 和 [KasmVNC 视频测试](../scripts/webvnc-lab/README.md#h264-视频测试)。

| 服务端 | 连接方式 | 实测结果 |
| --- | --- | --- |
| [LibVNCServer `583c971` 的 zippy 示例](https://github.com/LibVNC/libvncserver/tree/583c971d54a1a5381d0f74ecc57ba9c913d63d74) | TCP、websockify WS / WSS | 三种方式都以 Open H.264 接收 1280 × 720 首帧。各切换 12 次黑底文字和三色条，核对每个色带的 RGB，切到 ZRLE 后可切回 H.264。设定上限为 24 FPS。 |
| KasmVNC 1.5.2，启用 AVC 软件编码 | WSS | 设定上限为 30 FPS。确认键盘回显、24 次输入更新、全屏刷新、1024 × 768 → 1088 × 800 → 1024 × 768，以及切换到普通图像编码后恢复视频。400 × 336 图案的每通道平均绝对误差为 2.295，满量程 255。 |
| TigerVNC 和未启用视频的 KasmVNC 1.5.2 | websockify WS / WSS、KasmVNC WSS | 指定 H.264 后均收到 Tight。断开后重新连接，仍可显示画面并保留 24 FPS 上限。 |

Mac 原生窗口分别使用命令行解析出的 KasmVNC 配置和 `ferryvnc://` 解析出的 TCP 配置，检查流畅模式、30 FPS 设定上限、实际编码和解码器。关闭客户端解码器后，再连接支持视频的服务端，LibVNCServer 通过 WSS 返回 Tight，KasmVNC 返回 Tight QOI，两者均保留 24 FPS 上限。

首选 H.264 时，在 TigerVNC 和未启用视频的 KasmVNC 上显示 400 × 336 的[固定图案](../scripts/webvnc-lab/pattern.c)。手动测试从「流畅」切回「高清」，自动测试用模拟负载让画质控制器先降低画质，再进入空闲。恢复高清时保持画面静止，不手动刷新。TigerVNC 的 Tight JPEG 区域由无损 Tight 补刷，KasmVNC 的有损 WebP 区域由 QOI 补刷。两种服务端在推送和拉取模式下均恢复了全部 134,400 个像素，首选编码仍为 H.264。

回环 RFB 测试覆盖手动和自动恢复高清、混合 JPEG 和 H.264 的局部补刷、重叠更新、参考帧、单次多帧、奇数尺寸裁剪、重置和 64 个上下文的回收。本轮仅测试 Mac 客户端，未验证 Windows、Linux 客户端或 Apple 原生高性能模式。

在 M2 上用 FFmpeg 的 `testsrc2` 和 libx264 生成 30 帧低延迟 Baseline 样本。每组先预热再解码 60 帧，取三组平均单帧耗时的中位数。1280 × 720 为 1.11 ms，1920 × 1080 为 2.56 ms，3840 × 2160 为 11.05 ms。仅计解析、软件解码和 BGRX 转换，未包含服务端编码、网络传输、窗口绘制和显示时间。实际会话帧率需单独测量。

```sh
go test -count=1 -race ./internal/h264 ./internal/rfb ./internal/session
go test -count=1 -tags no_h264 ./...
go test -count=3 -run '^$' -bench '^BenchmarkDecodeH264$' -benchtime=60x -benchmem ./internal/h264
```

## Krfb、x0vncserver 和 WayVNC

2026-12-29，使用 macOS arm64 客户端和 NSGo v0.8.0，连接 Linux amd64 上的四个[隔离桌面](VNC-MATRIX.md#远端桌面兼容性测试)。都协商到 RFB 3.8。每个桌面采样 30 轮 1280×720 动态图案，另测画质切换、首选编码切换和全屏刷新。下表是同一轮结果，耗时包含 SSH 转发和图案切换，不能直接换算为上屏帧率。

| 服务端 | 认证方式 | 首帧 | 动态更新 P95 | 调整至 1024×640 |
| --- | --- | ---: | ---: | --- |
| Krfb 25.12.3，X11 | VNC 密码 | 496 ms | 186 ms | 服务端拒绝，原画面可继续刷新 |
| TigerVNC x0vncserver 1.15.0 | X509VNC | 341 ms | 121 ms | Xvfb 不支持该模式，原画面可继续刷新 |
| WayVNC 0.9.1，Sway | X509Plain | 291 ms | 132 ms | 成功并恢复原尺寸 |
| WayVNC 0.9.1，Sway | RA2_256 | 400 ms | 129 ms | 成功并恢复原尺寸 |

- 在 macOS 原生独立会话窗口检查首帧、认证方式和加密状态。X.509 连接通过命令行传入实验 CA，RSA-AES 连接核对通过 SSH 单独取得的公钥指纹。
- x0vncserver 另测软件包默认的 `TLSVnc,VncAuth`。Mac 端使用 GnuTLS 协商到 TLSVNC，按顺序完成身份风险确认、读取测试密码和首帧校验。
- 四个桌面均通过指定坐标点击、按键和双向中文剪贴板。Krfb 使用 [LibVNCServer 的直接 Provide](https://github.com/LibVNC/libvncserver/blob/LibVNCServer-0.9.15/src/libvncserver/rfbserver.c#L1917-L1923)。WayVNC 使用 [NeatVNC 的文本长度格式](https://github.com/any1/neatvnc/blob/v0.9.1/src/server.c#L1396-L1428)，末尾 NUL 在声明长度之外。交互用例另以竞态检测各重复 5 次。
- 本轮未连接 RealVNC，也未覆盖 Krfb 的 Wayland 门户、交互式邀请或实体显示器的模式切换。测试结果限于表中的环境和认证组合。

## 设备编辑、快速连接与窗口焦点

2026-12-29，在 macOS arm64 上使用 NSGo v0.8.0 和本机回环 VNC 对端验证。

- 原生窗口中，将已连接设备改名后仍显示「已连接」。改为另一个端口后，卡片、列表和详情显示「查看原窗口」，原连接继续接收画面。关闭原窗口后，新地址首次连接成功才出现在「最近」中。
- 原生窗口中，快速连接支持输入主机和端口后直接回车。另测带端口和不带端口的 IPv6 地址、超范围端口。模拟粘贴覆盖端口拆分、IPv6 区域标识和保留 WSS 路径。
- 原生窗口中，上传两个文件时将已有文件重命名为上传的文件名。冲突后目录刷新一次，显示三项，保留原选择和冲突提示。
- 在模拟窗口中轮流聚焦两个会话和设备中心，核对连续推送的停用和恢复。使用模拟剪贴板验证搜索期间暂停双向同步、取消延迟接收、恢复时不补发旧文本。未操作系统剪贴板。

```sh
go test -race -count=1 -run '^Test(DeviceRecentLogin|QuickConnectHostPort|PasteHostPort|SessionWindowDeviceEdit|UploadRefreshesDirectory|ClipboardDeviceSearchFocus|ClipboardAcrossSessionWindows|SessionWindowVideoFocus|BackgroundVideo)$' ./internal/app ./internal/ui/desktop
go tool nsgo test -target macos -count=1 -run '^Test(QuickConnectHostPort|SessionWindowDeviceEdit|UploadRefreshesDirectory|ClipboardAcrossSessionWindows|WebSocketForm|KasmVNCWSSPath|SessionWindows|FirstFrameDuringDeviceDetails|ConnectionLibrary|DeviceCenterViews|SessionTitleBar|ReconnectDisplayPreferences|DesktopHorizontalWheel|InterruptedDownloadReminder)$' ./internal/ui/desktop
```

## 会话重连与文件面板

2026-12-29，在 macOS arm64 上用 [NSGo v0.8.0](https://github.com/nsgo-dev/nsgo/releases/tag/v0.8.0) 验证原生窗口和模拟界面。VNC 对端监听本机回环地址，文件选择与保存使用临时目录。

- 重连等待首帧超过 30 秒仍占用原重试次数。显示首帧 29 秒后断线继续计数，满 30 秒后从第 1 次开始。
- 设备详情在首帧到达后更新最近连接时间，保持详情页打开也能使用刚保存的登录信息。编辑页保留未提交的改动。
- 原始比例和单屏选择在自动重连后保留。按 ID 0 跟踪重新排列的双屏，目标屏幕消失时回到全部桌面。另核对横向滚轮和修饰键的事件顺序。
- 下载中断后再次断线仍能看到提醒，确认后不再显示。批量上传只刷新当前目录一次，保留未变化的选择。覆盖面板收起、路径及重命名草稿、切换目录、条目变化与刷新失败后的恢复。

```sh
go test -race -count=1 -run '^Test(FirstFrameDuringDevice.*|ReconnectBudgetStartsAtFirstFrame|ReconnectDisplayPreferences|InterruptedDownloadReminder|UploadRefreshesDirectory|OriginalScrollAndFit|DesktopHorizontalWheel)$' ./internal/ui/desktop
go tool nsgo test -target macos -run '^Test(FirstFrameDuringDeviceDetails|ReconnectBudgetStartsAtFirstFrame|ReconnectDisplayPreferences|InterruptedDownloadReminder|UploadRefreshesDirectory|DesktopHorizontalWheel|SessionWindows)$' ./internal/ui/desktop
```

## WebSocket 与 KasmVNC

2026-12-28，macOS arm64 客户端经 SSH 转发连接 Linux amd64 Docker 测试机。复测步骤见[实验环境](../scripts/webvnc-lab/)与[互通测试](VNC-MATRIX.md#websocket-互通)。以下三组都完成了 RFB 3.8 握手、1024 × 768 首帧、12 次全帧刷新采样，并在单独的断线测试中重新拨号收到首帧。

| 服务 | 传输 | 认证 | 首帧主编码 |
| --- | --- | --- | --- |
| websockify 0.10.0 + TigerVNC 1.13.1 | WS | VNC 密码 | Tight |
| websockify 0.10.0 + TigerVNC 1.13.1 | WSS | VNC 密码 | Tight |
| 独立 KasmVNC 1.5.2 | WSS | HTTPS Basic | Tight QOI |

- 在 KasmVNC 的 xterm 中测试按键回显，使用 xdotool 确认鼠标抵达 (177, 165)。远端桌面从 1024 × 768 调到 1088 × 800 后恢复。第二个客户端加入和离开时，第一个客户端仍能刷新画面。
- 在客户端会话和测试容器的 X 剪贴板之间双向传递中文多行文本。此次测试未操作本机系统剪贴板。
- 对 400 × 336 的 RGB 图案连续两次执行高清、流畅、高清切换。两次高清阶段的 QOI 图案均与原始像素一致。流畅阶段观测到 Tight 和 WebP 混合编码，图案每通道平均绝对误差为 8.823（0 至 255）。数值仅代表该测试图案。
- 通过 macOS 原生表单测试。使用模拟 UI 驱动连接真实服务端，覆盖命令行直连、私有 CA 和系统链接手动登录。未测试操作系统分发链接，也未在 Windows 或 Linux 客户端重复本轮互通测试。

```sh
go test -race -count=1 ./...
go vet ./...
go tool nsgo test -target macos -run '^(TestWebSocketForm|TestKasmVNCForm)$' ./internal/ui/desktop
```

## 设备中心标题栏

2026-12-27，在 macOS arm64、Windows Server 2019 x64、Linux amd64 的 X11/Openbox 和 Wayland/Weston 环境验证设备中心。普通窗口和窄窗口均保留左侧导航，搜索、视图切换和添加按钮保持单行。打开详情、编辑、添加与快速连接抽屉后，面板从标题栏下沿展开。点击变暗的工具区只关闭抽屉。Linux 另测深色外观和左置系统按钮。Windows 隔离会话通过 Direct2D 离屏读取截图，未验证 Windows 11 的玻璃效果。

模拟测试另覆盖系统按钮双侧分布、搜索收起与展开、窗口缩放和进入全屏时保留查询及未保存的表单。原生测试需允许调整窗口大小，可将 `macos` 替换为 `windows` 或 `linux`。

```sh
go test -race -count=1 -run 'TestDeviceCenter(TitleBar.*|Views)$' ./internal/ui/desktop
go tool nsgo test -target macos -run 'Test(DeviceCenterTitleBar.*|SessionTitleBar|SessionWindows)$' ./internal/ui/desktop
```

## 独立会话标题栏

2026-12-27，使用本地模拟 VNC 服务端，在 macOS arm64、Windows Server 2019 x64 和 Ubuntu 24.04 amd64 上验证了独立会话标题栏、窄窗口、全屏浮栏、多会话和重试取消。Linux 分别在 X11/Openbox 和 Wayland/Weston 上通过。Windows 使用隔离会话，系统截图返回黑屏，测试时仅将截图改为 Direct2D 离屏读取。该系统使用不透明背景，未验证 Windows 11 的玻璃效果。

- 从 2 × 2 切换到 1920 × 1080 后，标题栏同步显示远端分辨率。点击左侧状态、刷新画面和打开文件浮层均未挤压画面或向远端发送鼠标事件。
- 500 × 360 窗口的长名称保持单行，系统按钮与三个操作图标互不遮挡。模拟环境另覆盖系统按钮左置、右置、两侧分布、最小化恢复及退出全屏后保留原画布。
- 采样测试使用模拟时钟，检查标题栏与连接详情共用网络和帧率读数。原生测试中的静态桌面只用于检查布局与交互。

在对应桌面系统运行以下命令，将 `macos` 替换为 `windows` 或 `linux` 可复测其他平台。窄窗口测试需要窗口管理器允许程序调整窗口大小。

```sh
go test -race -count=1 -run 'Test(SessionTitleBar.*|TitleMetrics|TitleRateAndLatency|FloatingToolbar|SessionWindows)$' ./internal/ui/desktop
go tool nsgo test -target macos -run 'Test(SessionTitleBar.*|FloatingToolbar|SessionWindows|SessionWindowRetryAndCancel)$' ./internal/ui/desktop
```

## 画面编码与更新调度

### 自适应编码、区域更新和真实服务端

2026-12-27，使用[自动化矩阵](VNC-MATRIX.md)验证握手、首帧、持续更新、切换编码与刷新。Linux arm64 容器内每个服务单独采样 50 轮。动态场景使用 1280 × 720 全彩图案，预热后切换两幅图案并检查标记，使用「流畅」画质。计时截止到客户端解码和像素校验完成，包含虚拟桌面的生成、捕获、编码、传输和解码。未接入 UI 帧率限制，更新轮数不能作为上屏 FPS。不同服务的捕获间隔和输出画质也不同。

| 服务端 | 采样结束时的主编码 | 首次有效像素 | 更新轮数/秒 | 单轮 P95 |
| --- | --- | ---: | ---: | ---: |
| TigerVNC 1.15.0 | Tight JPEG | 11.6 ms | 62.62 | 19.3 ms |
| Xtightvnc 1.3.10 | Tight | 9.8 ms | 17.27 | 62.5 ms |
| x11vnc 0.9.17 | Tight JPEG | 274.6 ms | 19.35 | 78.9 ms |
| WayVNC 0.9.1 | Tight JPEG | 25.8 ms | 26.92 | 43.3 ms |
| TurboVNC 3.3.3 | Tight JPEG | 117.3 ms | 17.62 | 61.5 ms |

- TurboVNC 两块 640 × 720 虚拟屏幕的单屏更新通过。增量拉取、连续推送都只观察到右半屏的更新，切回全桌面后两侧图案正确。模拟对端另覆盖屏幕移动、移除、跨屏 CopyRect 和区域超时回退。
- 静态场景只验证完整刷新。具名 QEMU 10.2.1 暂停机启动时选择 ZRLE，50 轮刷新通过。其静态刷新会逐渐降频，单轮 P95 约 2.48 秒。
- Windows Server 2019 x64 上的 TightVNC 2.8.85 使用隔离应用模式和回环连接，通过 30 次静态刷新，P95 为 10.7 ms。切换到 Zlib 首选时收到 Tight。UltraVNC 1.8.3.2 Windows x64 程序在 Linux amd64 的 Wine 10 与 Xvfb 下通过 30 次静态刷新，P95 为 107.2 ms。后者每次仅约 32 字节像素流量，不能代表动态画面或 Windows 原生性能。Apple 屏幕共享本轮没有实机结果。
- 自动编码单测覆盖吞吐、压缩比、解码耗时、缺少 RTT、服务端忽略请求、切换无收益及恢复。窗口生命周期测试验证非活动、后台和最小化时退出推送，重新激活后恢复。macOS 原生窗口通过画面模式、输入回显、两种切屏和两项画面诊断测试。

在 Apple M2 上以 `1ed42e3` 加入同一份基准作为对照，单独测量无损解压改动。使用 Go 1.27.5 和 `-cpu=4`，交替运行 5 轮，每轮至少 600 ms，取中位数。前三项使用 512 × 256 渐变和线条，预热后每个矩形分配次数从 38、33 和 42 次降为 0。后两项计入整帧 RFB 解析、解码和写入。

| 无损解码项目 | 优化前 | 优化后 |
| --- | ---: | ---: |
| Zlib | 1.101 ms | 0.743 ms |
| Tight RGB | 1.134 ms | 0.798 ms |
| ZRLE 原始像素块 | 1.169 ms | 0.823 ms |
| 4K Tight RGB | 77.12 ms | 54.76 ms |
| 4K Tight 双色调色板 | 4.90 ms | 4.88 ms |

```sh
FERRY_MATRIX_SAMPLES=50 scripts/test-vnc-matrix.sh
go test -cpu=4 -run '^$' -bench '^Benchmark(LosslessStreams|TightLossless4K)$' -benchmem -benchtime=600ms -count=5 ./internal/rfb
go test -race -count=1 -run 'Test(MeasuredEncoding|TightEncodingPreference|Encoding|VideoRegion|RegionRequest|BackgroundVideo|MonitorSwitch|UltraMonitorMenu)' ./internal/display ./internal/rfb ./internal/session ./internal/ui/desktop
```

### 画面调度、解码流水线与输入回显

2026-12-27，在 Apple M2 上对照 `2d304fe` 和本轮优化，固定 `-cpu=4`。按子项目交替运行新旧测试程序，各跑 4 轮，每轮至少 500 ms，取各自中位数。旧版补入相同的无损基准和快照计时包装，沿用原有的整段转换持锁方式。两版均启用本机 TurboJPEG。以下是分阶段的合成负载数据，环境负载和调度会影响结果，不能直接换算为实际帧率。

| 项目 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 1080p Tight JPEG | 1.96 ms | 1.43 ms |
| 4K Tight JPEG | 8.24 ms | 6.26 ms |
| 4K Tight 双色调色板 | 21.94 ms | 5.01 ms |
| 4K Tight RGB 无损 | 91.39 ms | 76.50 ms |
| 4K 全屏快照 | 2.95 ms | 2.32 ms |
| 4K 局部滚动快照 | 0.241 ms | 0.167 ms |
| 4K 插入符区域快照 | 26.2 µs | 26.5 µs |

前四项使用 480 × 270 分块，计入 RFB 解析、解码和写入帧缓冲。JPEG 使用质量 85。无损测试使用同一条 Tight 压缩流，双色图按线条生成掩码，RGB 图保留渐变。整屏 RGB 无损仍超过每帧 16.67 ms 的预算。JPEG 最多有 4 个解码槽，读到完整块后立即解码，按协议顺序写入。独立的大矩形仍走串行路径。

后三项使用 1120 × 640、像素比为 2 的视口。分配图像和复制未变像素移到了借用帧缓冲之前。全屏和局部滚动的借用耗时分别从 2.95 ms、0.241 ms 降至 1.89 ms、0.082 ms。该值取自测试源回调，排除了真实锁竞争和界面绘制。全屏每次仍分配约 33.18 MB，原生界面可以保留以前的不可变图块。原尺寸图块在 arm64 上使用 NEON，在支持 SSSE3 的 amd64 上使用 SSSE3。短尾、其他平台、`purego` 构建和竞态测试使用 Go 转换。

- 自动模式模拟 10、40、80、220 ms 往返延迟。在允许恢复连续推送时，处理负载从 45 ms 降到 4 ms 后可从 15 FPS 恢复到 30、60 FPS，连续过载后会延长重试间隔。仅支持拉取的服务端仍受往返延迟限制。
- 局部画质测试覆盖 4K 桌面内的 720p 动态区域、不可见屏幕、重复小块、积压和稀疏更新。补刷测试覆盖在途 JPEG、CopyRect、手动全刷、尺寸变化及忽略无损提示的服务端。
- 在 15 FPS 的模拟拉取中，按键、点击和拖动可使下一次已排队的增量请求从约 66.7 ms 提前至 33.3 ms，下一轮保持原有节奏。纯悬停不提前。界面队列测试连续准备 240 次快照再更新指针，只提交一次最新画面。
- 在本机回环 TCP 上用 NSGo 测试驱动向 1080p 模拟桌面分别发送 120 次点击和 120 次按键。对端每次返回唯一的 Tight 纯色标记，采样截止于画布末尾像素出现目标颜色。点击和按键 P95 分别为 18.03 ms 和 18.25 ms，包含驱动轮询时间，未计物理显示器刷新和真实服务器捕获。另用 macOS 原生窗口通过短回显测试。

```sh
go test -cpu=4 -run '^$' -bench '^Benchmark(TightJPEG|TightLossless4K)$' -benchmem -benchtime=500ms -count=4 ./internal/rfb
go test -cpu=4 -run '^$' -bench '^BenchmarkSnapshot4K$' -benchmem -benchtime=500ms -count=4 ./internal/display
go test -cpu=1,4 -run 'Test(FullRGBA|Snapshot|JPEG|Lossless|Lossy)' ./internal/display ./internal/rfb
go test -race -run 'Test(PushRecovery|LocalMotion|ViewportMotion|FrameCosts|InteractivePull|VideoRepair|VideoRestore|FrameQueue)' ./internal/display ./internal/session ./internal/ui/desktop
CGO_ENABLED=0 go test -count=1 -tags 'no_turbojpeg purego' ./...
FERRY_VIDEO_BENCH=1 go test -count=1 -run '^TestVideoInputEcho$' -v ./internal/ui/desktop
go tool nsgo test -target macos -run 'Test(VideoInputEcho|VideoReport|VideoReportJPEG|FrameModeMenu)$' ./internal/ui/desktop
```

### Tight JPEG 解码与分块刷新

2026-12-27，在 Apple M2 上对比 `185af40` 与新版。旧版本只补入同一份基准测试。每个分辨率使用相同的渐变与线条图案，以 480 × 270 分块，JPEG 质量 85。表中为三轮中位数，计入 RFB 解析、解码和写入帧缓冲区，不含网络、界面转换和屏幕绘制。

| 整屏更新 | 旧版串行 Go | 并行 Go | 随包 TurboJPEG 3.2.2 |
| --- | ---: | ---: | ---: |
| 1920 × 1080 | 20.95 ms | 6.42 ms | 1.55 ms |
| 3840 × 2160 | 86.10 ms | 26.08 ms | 7.64 ms |

单独测试将 3840 × 2160 画面适配到 1120 × 640、像素比 1 的视口。整屏转换中位数从 10.58 ms 降至 1.89 ms，局部滚动从 1.09 ms 降至 0.18 ms。为保持交给原生界面的像素不可变，整屏快照仍分配约 8.36 MB。以上数据无法直接换算成远程桌面的实际显示帧率。

macOS arm64、Linux arm64、Linux x64 和 Windows x64 均使用随包库运行解码测试。Linux arm64 容器和 Windows Server 2019 x64 还验证了缺库和无效动态库两种回退路径。

Windows Server 2019 x64 上，回环请求和界面提交可能在同一个时钟刻度内完成。在带有安装包 DLL 和缺少 DLL 的目录中，分别连续运行 10 轮 `TestVideoReport`、`TestVideoReportSameTick` 和 `TestVideoReportJPEG`，全部通过。另用临时测试日志检查无头界面的实际文本，确认零耗时显示为 `0.0 ms`。尚未回包或已过期的 Fence 样本不显示往返时间。

在 Debian 13 x64、4 个逻辑处理器的 Xeon Platinum 上，用同一份 Linux 测试程序对比无库自动回退和加载 DEB 内的库。每轮至少 500 ms，三轮中位数如下。另用 `no_turbojpeg` 构建独立复测，99 项 RFB 测试全部通过。

| 整屏更新 | 并行 Go 回退 | 随包 TurboJPEG 3.2.2 |
| --- | ---: | ---: |
| 1920 × 1080 | 20.50 ms | 7.79 ms |
| 3840 × 2160 | 86.84 ms | 28.65 ms |

macOS arm64 和 Debian 13 x64 均通过 328 项常规测试，另有 6 项 macOS 原生窗口测试通过。两项需要独立 x11vnc 服务的测试在 1920 × 1080 虚拟桌面单独运行，覆盖首帧、键鼠、缩放和文件面板。

- Ubuntu 24.04 x64 容器中，从 DEB 解出的应用能打开主窗口。GTK 4.14.5 下 5 项原生窗口测试通过，性能详情显示 TurboJPEG。x11vnc 0.9.16 下 0 字节至 100 MiB 的 7 种大小文件均通过往返校验。
- Ubuntu 26.04 arm64 容器中验证了 0 字节至 1 MiB 文件往返。

```sh
go test -run '^TestJPEG' -cpu 1,4,8 ./internal/rfb
go test -run '^$' -bench '^BenchmarkTightJPEG$' -benchmem -benchtime=700ms -count=3 ./internal/rfb
go test -tags no_turbojpeg -run '^$' -bench '^BenchmarkTightJPEG$' -benchmem -benchtime=700ms -count=3 ./internal/rfb
go test -run '^$' -bench '^BenchmarkFrame4K$' -benchmem -benchtime=500ms -count=3 ./internal/display
```

默认基准会查找本机的 TurboJPEG。要对照随包版本，可按[发布工作流](../.github/workflows/ci.yml)的目录结构放置动态库，通过 `go test -c` 将 RFB 测试程序编译到应用可执行文件对应的位置，使用 `-test.run '^$' -test.bench '^BenchmarkTightJPEG$'` 运行。先用同目录下的解码测试程序确认 `TestDecoder` 通过且未跳过。

### 服务端互通

2026-12-27，在 Ubuntu 26.04 arm64 隔离容器中，以 800 × 600、24 位色深显示渐变图案，依次请求自动初始画质、流畅、省流、高清、流畅和自动初始画质。每次切换后手动全刷并在左上角绘制色块，检查完整画面和后续增量更新。

| 服务端 | 实际编码 | 更新方式 |
|---|---|---|
| TigerVNC 1.15.0 | Tight 和 Tight JPEG | 确认 Fence 和连续更新。省流切回拉取，恢复推送后调整到 810 × 620 仍能刷新 |
| Xtightvnc 1.3.10 | Tight 和 Tight JPEG | 增量请求流水线 |
| x11vnc 0.9.17 | Tight 和 Tight JPEG | 增量请求流水线 |

另在 Xtightvnc 上用临时测试配置只声明独立 Zlib 编码 6。检查 320 × 240 首帧和四次改色刷新，共解码 15 个矩形，采样颜色一致。桌面模拟测试让每次像素传输等待约 40 毫秒，验证持续大面积变化时自动请求 JPEG 8、压缩等级 2，静止约 3 秒后恢复无损、压缩等级 6。macOS 原生窗口还验证了请求 JPEG 时收到普通 Tight 的诊断显示。

### 模拟延迟下的更新频率

对同一个 TigerVNC 桌面，在双向传输队列各加入 25 毫秒延迟，Fence 实测往返约 51 至 56 毫秒。固定无损画质和每秒 60 次的增量请求上限，每秒绘制 60 次 80 × 80 色块，交替测量两种更新方式。每轮 3 秒，统计会话层解码后可供显示的非空更新。

| 方式 | 三轮更新次数 | 每秒更新次数中位数 |
|---|---|---|
| 增量请求流水线 | 53、54、54 | 18.0 |
| 连续推送 | 178、178、178 | 59.3 |

此测试只比较小区域更新的交付速度，未计入界面渲染，不能据此推算公网或全屏视频的帧率。以下命令可复测协议、调度、画质与界面逻辑，网络对照需另行配置测试服务端和延迟。

```sh
go test -race -count=1 -run 'Test(.*Quality|PixelZlib|FrameStats|Video|Fence|ContinuousUpdates|FrameMode)' ./internal/rfb ./internal/session ./internal/display ./internal/ui/desktop
go tool nsgo test -target macos -run 'Test(VideoReport|FrameModeMenu|FrameModeReadOnlyKeyboard|ProtocolDiagnostics|SessionInfo)$' ./internal/ui/desktop
```

## 认证、协议诊断与 UltraVNC 多屏

2026-12-27，在本机隔离的 Ubuntu arm64 容器中启动 Xtightvnc 1.3.10。分别启用 VNC 密码和免登录，每种配置都用「Tight」和「自动协商」连接。四次连接均收到 640 × 480 首帧并完成手动刷新。指定 Tight 时分别协商 Type 16 下的 VncAuth 和免登录。自动协商时，密码连接直接选用 Type 2，免登录连接选用 Type 16。此项仅验证桌面协议。

同日，在 Ubuntu 26.04（Linux arm64）上使用 TigerVNC 1.15.0，分别只提供 TLSNone、TLSVNC 和 TLSPlain。每种方式均测试自动协商和手动指定，六组匿名 TLS 连接均完成登录、接收首帧和刷新画面。macOS arm64 客户端通过本地转发连接同一组服务，六组复测也通过。两个平台均使用本机 GnuTLS 完成内存连接上的多记录传输、断开和握手失败清理测试。

复测时请在隔离网络内使用测试账号，按[协议与登录认证](GUIDE.md#协议与登录认证)配置客户端。

- **认证与诊断**　连接同时提供多种方式的服务器，点击 ⓘ →「连接诊断」，确认默认只显示协议、认证、加密、编码和更新方式。展开「协商详情」核对服务端提供的安全类型和实际选择。再指定服务器未提供的方式，在连接失败提示下展开「协商详情」，核对失败阶段和已收到的选项。若经过 Type 17，分别检查初始列表和 `AuthContinue` 后的列表。
- **MS-Logon 和匿名 TLS**　分别验证取消和确认。确认后中断连接，应无自动重连，文件传输可用时应只走桌面连接。用仅提供 TLSNone、TLSVNC 或 TLSPlain 的服务器复测匿名 TLS。Windows x64 安装包已附带 GnuTLS，macOS 和 Linux 需准备本机运行库。开启严格 TLS 后应拒绝这些连接。
- **Windows 运行库**　在 Git Bash 中执行 `scripts/test-windows-gnutls.sh dist/FerryVNC-<版本>-windows_x64`，用目标目录的 DLL 验证内存握手、双向读写、关闭清理和 VeNCrypt 协商。发布工作流对最终选中的安装目录执行同一检查。另用临时副本分别移除主库、依赖 DLL，手选 TLSVNC 时应分别提示缺库和缺依赖。自动协商连接同时提供 TLSVNC 与普通 VNC 的服务器时，应提示画面未加密，并在协商详情中保留跳过匿名 TLS 的原因。每轮重新启动客户端。
- **UltraVNC 多屏**　让服务端只报告 `MonitorInfo` 多屏数量，选择「更多」→「显示器」中的第二块屏幕，核对远端画面。只读会话不能请求切屏。服务端改为报告标准多屏布局后，应可在本地选择「全部显示器」或单屏。

以下测试用模拟对端检查 Tight 的握手和初始化、MS-Logon 的凭据交换与确认、VeNCrypt 子类型选择与严格 TLS 限制，以及 UltraVNC 多屏切换、只读限制与屏幕移除。

```sh
go test -race -count=1 ./internal/anontls
go test -race -count=1 -run 'Test(Tight|MSLogon|VeNCrypt|UltraMonitor|Diagnostics|ProtocolDiag|Unverified)' ./internal/rfb ./internal/session ./internal/app ./internal/ui/desktop
```

### 按需登录和设备指纹

模拟 VeNCrypt 服务端分别验证未提供凭据、仅提供密码和已有设备三条路径。首次校验证书时先显示身份确认。需要账号时保持当前连接，认证失败后保留本次用户名并清空密码。首帧前退出不保存指纹，首帧后复用相同指纹，忘记后应重新提示。检查仅补录账号时设备原凭据不变，独立下载不重复询问。

```sh
go test -race -count=1 -run 'Test(UsernamePrompt|DirectUsernamePrompt|PromptedDeviceRetry|DeviceCertificateMemory|ChangedDeviceIdentity|DirectSavedIdentity|RememberCertificateChecks|ProfileCustomCA|ImportCAOption|DeviceIdentityDuringEdits|NegotiationError)' ./internal/app ./internal/session ./internal/ui/desktop
```

### 认证、键盘和剪贴板回归

使用本机回环连接和内存凭据库。检查保存密码失效后能在原连接补录，认证失败时不再推荐旧密码，收到首帧后才写入新密码。模拟 UltraVNC 同时提供 Type 17、VNC 和 VeNCrypt，检查无需用户名的登录方式、严格 TLS 限制及独立下载的认证选择。

模拟 GTK 布局切换时，检查当前画面、焦点和新按键的 RFB 事件。组合键测试覆盖 Ctrl、Shift 和字母键的六种松键顺序，以及拖拽、重复输入和清理。剪贴板测试覆盖隐藏和恢复设备表单、关闭其他最小化会话和手动发送空内容。

```sh
go test -count=1 -run '^Test(UltraVeNCryptPasswordRetry|UltraDirectPasswordExcludedByPolicy|UltraAuxiliary.*|SavedPasswordLookupFailure|UnavailableSavedPassword)$' ./internal/rfb ./internal/session ./internal/ui/desktop
go test -count=1 -run '^Test(LayoutLabels|LinuxLayoutChangeKeepsDesktop|NativeModifierRelease|ModifierReleaseDuringDrag|ShiftRepeatAndBlur|PhysicalModifierReleaseOnDesktop|ManualClipboardWithoutText|ClipboardCenterVisibility|ClipboardClosingMinimizedSession)$' ./internal/ui/desktop
```

原生窗口测试使用系统键盘事件和测试时钟，检查按住方向键期间释放 Shift、快捷键、密码补录、重试取消和多窗口剪贴板限制。布局动态切换、失焦松键顺序及剪贴板内容变化由上面的模拟测试覆盖。

```sh
go tool nsgo test -target macos -run '^Test(UnavailableSavedPassword|SessionWindowRetryAndCancel|DesktopShortcutsAndRefresh|ClipboardAcrossSessionWindows|PhysicalModifierReleaseOnDesktop)$' ./internal/ui/desktop
```

### 重连、代理补录和跨进程剪贴板

- 在首帧前断开回环 VNC 会话，等自动重连显示首帧后检查内存凭据库。第二次断线重连不能覆盖其他会话更新的密码。
- 用本机 SOCKS5 代理模拟需要补录网关密码的设备，核对命令行、环境变量和显式空密码。代理拒绝后可重试，改用另一个用户名或 VNC 认证被拒后需重新输入。SSH 用例覆盖无密钥和 Agent 时的提示与取消。
- 用独立测试进程共享临时缓存，在模拟会话中验证窗口可见、最小化、短暂恢复、进程退出和显式重新开启同步。用例使用模拟剪贴板，不读写系统剪贴板。

```sh
go test -race -count=1 -run '^Test(ReconnectBeforeFirstFrame.*|DirectGateway.*|ClipboardAcrossProcesses|ClipboardPeerCancelsDelayedReceive|VisibilityLifetime|UnavailableDirectory)$' ./internal/clipguard ./internal/ui/desktop
```

## 加密会话与显示器

2026-12-27，在本机隔离的 Ubuntu arm64 容器中启动 TigerVNC 1.15.0，分别只提供 VncAuth、RA2、RA2_256、RA2ne、RA2ne_256。五种模式都完成首帧、手动刷新、键鼠发送和分辨率往返（640 × 480 → 1024 × 768 → 853 × 537 → 640 × 480）。RSA-AES 连接均核对了测试公钥。RA2_256 会话还验证了服务端从单屏变为两块并排的 640 × 480 屏幕，再恢复单屏。多屏期间客户端拒绝发送单屏调整请求。

macOS 原生窗口连接模拟对端，验证认证选择、切屏后的图像和鼠标落点、屏幕重排和移除、连续拖动窗口时的请求合并，以及服务端拒绝后仍能刷新。RFB 4.0、4.1、5.0 的 3.8 协商路径用模拟对端覆盖。本轮未连接真实的 RealVNC 和 Apple 屏幕共享服务。

```sh
go test -race -count=1 -run 'Test(ProtocolVersions|RA2|Layout|InvalidateLayout|Resize|MonitorSwitch|FollowWindow|AuthenticationPicker|SessionNegotiation)' ./internal/rfb ./internal/session ./internal/app ./internal/ui/desktop
go tool nsgo test -target macos -run 'Test(MonitorSwitch|FollowWindow|AuthenticationPicker|SessionInfo|SessionWindows)$' ./internal/ui/desktop
```

## 待验收清单

完成一项后，记录提交、系统版本、架构、显示后端、测试步骤和实测结果。涉及文件往返时，比较原件、服务端文件和下载件的 SHA-256。

### 桌面与输入

- [ ] 在 Windows 会话窗口切换键盘布局，复查 Shift 标点、数字行和常用快捷键。Linux 和 macOS 复查 AZERTY 数字行与 ISO 键。确认切换焦点后远端没有卡键。
- [ ] 让两个远程会话同时可见，确认只能手动收发文本。最小化其他会话后显式开启「仅同步此窗口」，确认旧内容不外发。恢复另一个窗口后再次复制，两个远端都不应收到新文本。
- [ ] 在实体 Retina、高 DPI、分数缩放和多显示器环境下切换全屏、原始比例和适应窗口。开关文件侧栏后点击画面四角、滚动，并将鼠标拖出窗口再释放，确认落点和按键状态正确。
- [ ] 用实体鼠标和触控板验证横向、纵向、斜向、反向滑动和惯性滚动。确认拖动中滚动不松开鼠标按钮。切换窗口后不应带入前一次滑动的余量。
- [ ] 在 macOS、Linux 和 Windows 上按住修饰键切换窗口，再返回远程桌面，确认没有卡键或重复抬键。验证系统组合键，尤其是 macOS 的 Command 组合键。
- [ ] 在 macOS 和 Windows 上用其他应用双向复制中英文和多行文本。自动同步关闭时，手动接收前本机剪贴板应保持不变。开启后检查新文本只同步一次、启用前的内容不外发，断开后停止同步。对仅支持 Latin-1 的连接，发送中文应得到提示，远端内容应保持不变。
- [ ] 在 Linux arm64 实机运行最新 GTK 包，验证启动、首帧、键鼠、缩放和文件往返。在实际使用的 Wayland 桌面上复测多屏切换、焦点和缩放。
- [ ] 在实体高 DPI 屏幕上核对远端光标的热点、透明区域和缩放。切换只读模式后确认不会发送键鼠、剪贴板或文件命令。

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

### 扩展剪贴板

- 在 Linux amd64 的 TigerVNC 1.15.0 上，用本地 macOS arm64 客户端的会话代码和远端 X11 剪贴板双向传输中文、多行文本和表情。基线 `7e3be8a` 在第一次接收时断开。修复版可读取以 zlib 同步刷新结束的消息，也会检查完整流的校验和。模拟测试覆盖截断、非法 UTF-8、缺少结尾空字符和解压超限。
- 让独立的 `xclip` 进程连续更新剪贴板 34 次和 128 次。两轮的最终文本均一致，随后可以刷新桌面。远端可能合并中间变化。向远端连续提供三次同一份 12 MiB 文本，每次均收到独立请求，远端读取结果的 SHA-256 均与原文一致。
- 在回环测试中阻塞首条回复，继续发送重复请求、34 条通知和一帧画面。应在解除阻塞前读到新像素。相邻且内容相同的回复共享快照和编码结果，仍按顺序逐条发送。最多保留 32 组回复、32 MiB 文本。不同回复占满预算时接收会等待队列腾出空间，取消连接或写入失败会唤醒等待者。

### x11vnc 剪贴板

- 同一桌面的 x11vnc 0.9.17 文件传输入口使用 RFB 3.6，未协商 UTF-8。先前的 10 秒等待窗口过短，延长后在发起连接后 15.88 秒收到了远端的 ASCII 文本。默认同时轮询 PRIMARY 和 CLIPBOARD 时，旧选区可能先到。见[剪贴板排错](X11VNC.md#剪贴板排错)。
- 在启用 `-noprimary` 的新进程和常驻进程上，用本地 NSGo 模拟剪贴板和实际 VNC 连接测试。首帧后点一次「接收文本」，远端用 `xclip -selection clipboard -target STRING` 写入多行文本。冷启动约 16.34 秒收到全文。随后手动接收第二条、自动同步第三条、本机发送的 SHA-256 校验和同一连接的文件列表均通过。常驻进程上同样通过。
- 模拟对端另覆盖等待中再次复制相同文本、手动发送、取消、断开、切换自动同步、超时及 RFB 3.3 不等待。实机验证了等长且前 32 字节相同时的服务端漏发，执行 `x11vnc -R resend_clipboard` 后收到了新文本。

### 隐藏目录和超大目录

在隔离的 Linux arm64 环境中，用 x11vnc 0.9.17 和 NSGo 无头界面验证。macOS arm64 上的 Go 全量测试、竞态检测、静态检查和关闭 CGO 的核心测试均通过。NSGo 默认套件通过 146 项，跳过的两项已在 1080p 单连接和 4K 独立下载环境中单独通过。Windows 和 Linux amd64 交叉编译通过。

- 新建 `.hidden` 时输入框保留，远端磁盘上没有生成该目录。改成 `report.1` 后可创建并刷新显示。手动输入已有的 `.cache` 绝对路径可列出其内容。
- 文件面板能显示 100,000 项。增加到 100,001 项后，进入目录时出现超限提示，原目录仍可用。通过路径栏切换到其他目录后，新建、上传和下载均成功。
- 在 103,000 项的目录上，旧版会停用文件通道。修复后可在同一连接上重新列出父目录、刷新画面和传输文件，原件、远端文件和下载件的 SHA-256 一致。
- 模拟服务端分别返回正常结束标记、错误类型的空报文及迟迟不结束的列表。只有正常结束后才会复用文件通道。超限后的剩余报文共用一次超时预算。

### 会话与文件操作回归

以 `80324c1` 为基线，修复提交为 `294d07c` 至 `06519aa`。macOS arm64 上的 Go 全量测试、竞态检测、静态检查和关闭 CGO 的核心测试均通过。NSGo 默认测试通过 142 项，跳过的两项已在隔离环境单独通过。Windows 和 Linux amd64 交叉编译通过。

- **断开**　模拟网络写入受阻，在 NSGo 无头界面点击「断开」，50 毫秒后继续点击、按键和滚动。旧版 40 次中有 39 次收到多余输入，修复后 40 次均收到原先的释放事件，随后没有额外输入。会话层的断开测试另跑 20 轮竞态检测。
- **重新聚焦**　在 Linux arm64 的 GTK 原生窗口按下左或右 Ctrl，再点击画面并按 D。松开 Ctrl 后再次按 D。远端 xterm 收到的字节从 `64 64` 变为 `04 64`，与先聚焦再按 Ctrl 的结果一致。
- **扩展剪贴板**　模拟上传块或剪贴板回复写入受阻，在恢复写入前已能读取更新后的像素。后续对重复回复和积压的测试见[扩展剪贴板](#扩展剪贴板)。
- **自动重连**　在回环地址模拟 SOCKS5 网关。已连接后关闭网关，首次重连失败，界面进入第 2 次重试。恢复同一端口的网关后重新连上桌面。明确拒绝登录和取消连接均不重试。
- **文件操作**　在 x11vnc 0.9.17 的同一目录放置 `abc*def` 和 `normal.txt`，正常文件可下载，新增文件可上传。整目录下载在预检时提示不支持的名称。向只读目录上传被拒后，磁盘和待核对列表均无临时文件，随后向可写目录上传成功。模拟界面另验证隐藏项计数和重连后的面板状态。
- **文件往返**　在隔离的 Linux arm64 环境中，1080p 单连接和 4K 独立下载模式均通过 0 字节至 100 MiB 七种大小和可压缩文件的三方 SHA-256 校验。另验证中文文件夹、重名、改名、删除、取消下载后的刷新和独立连接取消后的回退。文件选择使用模拟对话框。

### Shift 输入

- 在 Linux arm64 上，用两个独立的 Xvfb 分别运行 GTK 客户端和 x11vnc 0.9.17。美式布局下，通过 xdotool 向客户端发送 Shift+A、Shift+1、Shift+B、Shift+2。远端 xterm 在 `80324c1` 收到 `a1b2`，修复后收到 `A!B@`。左右 Shift 配合数字行、11 个标点键、先松 Shift 再松字母、按住 Shift 重新聚焦和恢复普通输入均通过。
- 运行 `go test -count=20 -run '^TestShift' .` 复测字符转换、自动重复、失焦释放和 Shift+点击的事件顺序。实体键盘和非美式布局仍需实测。

### 单连接与批量上传回归

- macOS arm64 和 Linux amd64 的全量测试、竞态检测、静态检查、关闭 CGO 的核心测试、20 轮文件协议测试和原生构建均通过。NSGo 无头测试通过 118 项、跳过 2 项，macOS 原生窗口通过 19 项、跳过 15 项。文件夹用例在两平台各重复 100 轮通过。
- macOS arm64 原生窗口通过 SSH 隧道连接 4K x11vnc，验证了首帧、键鼠、缩放和文件面板。强制激活测试窗口时曾未取得焦点，去掉 `-activate` 后通过。另用模拟选择器完成中文文件名上传和下载。
- 模拟连接覆盖短时写入堵塞、积压超限、剪贴板能力变化、相同文本重复复制、滚轮方向、触控板合并和独立下载结束后的测速。桌面检查会忽略单独的光标通知。
- 同目录 513 个文件只请求 3 次目录列表。已验证超长临时路径会在建目录前报错，确认后可以继续取消，断线重连可查看未确认的临时文件，删除成功但刷新失败时旧项目不可再操作。
- 真实 x11vnc 上，两种模式均通过 0 字节至 100 MiB 的七组文件及可压缩文件往返、中文文件夹、空目录、重名、改名、删除和取消。原件、服务端文件、下载件的 SHA-256 一致。独立下载取消后，主连接可重新列目录并下载。

### 桌面与文件功能回归

- macOS arm64、Linux amd64 上的 Go 全量测试、竞态检测、静态检查、关闭 CGO 的核心测试、文件模块 20 轮和文件夹用例 100 轮均通过。Linux 无 CGO 测试曾发现模拟端假设两个请求的顺序固定，调整为收到文件请求后暂缓回复文件头，在此期间验证桌面刷新。
- macOS 原生构建、DMG 校验和 Linux 原生可执行文件构建通过。NSGo 默认测试 103 项通过，2 项依赖隔离服务的测试单独通过。macOS 原生套件 17 项通过、11 项按环境跳过。自动重连、只读、组合键、刷新和删除回执丢失后的核对使用模拟服务端。光标形状与双向自动同步使用模拟界面。
- macOS 原生窗口通过 SSH 隧道连接独立 4K 桌面，首帧、键鼠、切换比例和目录浏览通过。首次外层脚本 50 秒超时，激活窗口并延长时限后整项用时 72 秒。协议测试完成六种大小及文件夹往返，六种大小和可压缩文件的三份 SHA-256 均一致。模拟文件选择器完成中文文件上传下载。
- Linux X11 的 GTK 原生窗口完成 4K、100 MiB 往返。单连接上传和下载各抽测一次按键回显，分别为 193 和 441 毫秒，独立下载模式下分别为 134 和 387 毫秒。两种模式均在传输结束前看到回显。
- 同一服务配置下，协议测试在两种模式均通过七种大小和可压缩文件的三份哈希校验，以及中文文件夹、空目录、重名跳过、重命名、文件与空目录删除、非空目录拒删和取消后桌面刷新。先传小文件再传 100 MiB 时，独立下载模式下上传回显初测未在传输期间出现，修复后两轮分别为 0.85 秒和 1.80 秒。连续采样见[性能对照](#4k-连续传输与回显)。
- 本轮没有复测 Windows、Linux arm64 和 Wayland。下表为早期版本记录。

### 初版验收

macOS arm64、Linux amd64 和 Windows amd64 的 Go 全量测试、静态检查及文件模块 20 轮测试均已通过。三端 NSGo 默认套件各有 50 项通过、0 项失败，另有 2 项依赖隔离环境的用例单独运行。macOS arm64 和 Linux amd64 已通过竞态检测。Intel Mac 不在本轮验收范围内。

| 客户端 | 构建与启动 | 桌面与文件 |
| --- | --- | --- |
| macOS arm64 | 本机原生构建，应用启动和 DMG 校验通过 | 4K 首帧、缩放、全屏、键鼠及中英文截图通过。六种大小的文件往返与模拟选择器上传下载通过 |
| Linux amd64 | Ubuntu 24.04，GTK 4.14，X11 和无头 Wayland 均已启动 | 七种大小的文件往返通过。两种后端均验证了 4K 传输中回显。X11 另通过原生对话框、全屏及中英文双向剪贴板测试 |
| Linux arm64 | 交叉构建，QEMU 运行核心测试 | arm64 会话程序连接真实 x11vnc，六种大小的文件往返和失败恢复通过 |
| Windows amd64 | 原生构建 exe 与安装包，在已登录的交互桌面启动最终程序 | 六种大小的文件往返与模拟选择器通过。另在原生测试窗口显示 4K 桌面并完成 8 MiB 中文文件往返 |

六种大小为 0、1、8191、8192、8193 字节和 1 MiB，第七种为 100 MiB。已核对三份文件哈希，拒绝和取消下载后均能收到下一帧。以下几项有独立验证记录。

- Linux X11 的 GTK 对话框通过取消、多选三项且一项重名、中文另存和批量下载测试。用 xclip 验证了本地 CLIPBOARD 和远端 PRIMARY、CLIPBOARD 的实际内容。
- 对声明 RFB 3.6 且剪贴板能力为 `0x17000001` 的 x11vnc，实测可用普通 CutText 收发 UTF-8，无效 UTF-8 按 Latin-1 解码。其他服务器即使给出相同标志，也可能使用不同字符集。
- Linux 在 4 KiB 的独立 tmpfs 中接收 8192 字节的模拟数据块，实际触发磁盘满。客户端发送 Abort、停用本次文件功能并清理未完成的下载。
- 模拟对端测试覆盖取消排队与出队竞争、改名回执丢失、切换用户后再重连、核对原路径和禁止自动重传。
- 四个构建目录均已核对架构和第三方许可。`dist/releases` 下的 10 项 SHA-256 校验通过。

### x11vnc 原生 TLS 文件传输

macOS arm64 客户端连接 Debian 13 上的 x11vnc 0.9.17 与 LibVNCServer 0.9.15，使用 RFB 3.8、VeNCrypt、`-shared -ultrafilexfer` 和手动启用的 x11vnc 文件传输。服务端只提供 TLSVNC（258）与 X509VNC（261），桌面为 1290 × 970 的 Xfce 会话。

| 验证方式 | 结果 |
| --- | --- |
| X509VNC 公网直连 | 导入专用 CA 后按 IP 严格校验。单连接和独立下载均通过，独立连接实际收到文件数据。 |
| TLSVNC 经 SSH 隧道连接同一端口 | 使用桌面连接传输，未另建匿名下载连接。 |
| TigerVNC 1.15.0 对照 | TLSVNC 收到桌面首帧，未开启 x11vnc 兼容模式时文件功能保持关闭。 |

以上三组文件往返均使用 1,048,577 字节的随机数据和中文文件名。目录列表、上传、下载、删除及传输后刷新通过，本机原件、服务器落盘文件、下载件的 SHA-256 一致。另用本机临时签名的 macOS 应用包连接上述两种服务，确认收到画面，匿名 TLS 加载了包内 GnuTLS。

在一次性 Linux 环境运行 `scripts/test-x11vnc.sh` 可复测原生 TLS。脚本生成临时证书，在回环地址验证 TLSVNC、X509VNC、TLSNone 和 X509None 下的中文文件往返、下载通道选择、关闭文件传输及只读模式。隔离的 Alpine 环境中，x11vnc 0.9.17 的四种认证均通过。Ubuntu 24.04 的 x11vnc 0.9.16 两种 X.509 认证通过，匿名 TLS 可能在握手时报告 `no shared cipher`。脚本仅在该旧版本出现这一服务端错误时跳过匿名 TLS 用例。

### UltraVNC 兼容性

通过 NEC 访问 x11vnc 时，使用 `go test -count=1 -run '^Test(Ultra.*|SharedAppleGreeting|AppleBannerDoesNotNegotiateUltra)$' ./internal/rfb` 回归 Type 17 的声明顺序、第二轮登录选择、重试和 Apple 兼容性。测试不依赖外部服务。

另在本机隔离环境运行 NEC 的 VNC 代理和 x11vnc 0.9.17（`-ultrafilexfer`，RFB 3.6）。JumpServer Core 的授权和审计 API 由本机测试服务应答。FerryVNC 使用实际会话和文件传输代码，开启「UltraVNC 文件传输」，关闭「x11vnc 文件传输兼容」和「独立下载连接」。

| NEC 提供的认证 | RFB 3.8 和 3.889 两种版本标识的结果 |
| --- | --- |
| TLS 优先 | 先选择 Type 17，再自动选择 X509Plain、指定严格 TLS 或指定 RA2ne（Type 6），共 6 组通过。 |
| 强制 TLS | 先选择 Type 17，再自动选择 X509Plain 或指定严格 TLS，共 4 组通过。手选 RA2ne 均未登录。 |

每组上传 1,048,577 字节随机数据，核对资产磁盘、目录列表和下载文件，删除样本后刷新桌面。三端 SHA-256 一致。X509Plain 使用 TLS 1.3 校验证书链和 IP，RA2ne 核验网关公钥指纹。四种网关配置在证书不受信任时均终止连接，没有请求密码或重试其他认证。

运行 `go test -race -count=1 ./internal/rfb ./internal/session ./internal/uvft ./internal/app ./internal/ui/desktop`。模拟对端覆盖 Apple 3.889、Type 17 续接认证、异常状态、RA2ne 两种凭据格式、文件权限拒绝、Unicode 目录协商和独立连接不匹配。Apple 屏幕共享仍需实机验证。

在隔离的 Linux arm64 环境通过回环地址连接 TigerVNC 1.15.0，分别仅启用 VncAuth、RA2ne 和 RA2ne_256。三种模式均收到 640 × 480 首帧并完成手动刷新，均未启用文件功能。x11vnc 0.9.17 启用 `-shared -ultrafilexfer` 后，单连接和独立下载均通过文件及目录往返、内容校验和传输中断后刷新测试。

#### Windows 客户端互通

2026-12-26，在 Windows Server 2019 x64 上运行由当前工作区编译的 Go 会话层测试程序。通过临时测试用例调用 FerryVNC 的连接、刷新和文件接口。Windows 服务端使用本机回环，隔离的 Linux 和 Wine 服务端通过 SSH 转发。此次未操作图形客户端、键鼠或剪贴板。

| 服务端 | 认证和协议 | 结果 |
| --- | --- | --- |
| TightVNC 2.8.85，Windows 应用模式 | RFB 3.8，VncAuth | 收到 1024 × 768 首帧并刷新，未启用 UltraVNC 文件传输 |
| TigerVNC 1.15.0，Linux | RFB 3.8，分别验证 VncAuth、RA2ne、RA2ne_256 | 三种模式均收到 640 × 480 首帧并刷新，核对了两次 RSA 公钥指纹，未启用文件传输 |
| x11vnc 0.9.17，Linux | 3.6 声明，3.3 握手，VncAuth | 收到 640 × 480 首帧并刷新，文件往返通过 |
| UltraVNC 1.8.3.2，Windows 原生服务 | RFB 3.8，Type 17、AuthContinue、VncAuth | 收到 1920 × 874 首帧并刷新。只读、单连接、独立下载和服务器拒绝文件访问四组测试均通过 |
| UltraVNC 1.8.3.2，Windows SSH 会话 | Type 17、AuthContinue、VncAuth | 认证通过，服务端创建桌面位图失败，未收到首帧 |
| 同一份 WinVNC 1.8.3.2，Wine 10.0 和 Xvfb | RFB 3.8，Type 17、AuthContinue、VncAuth | 收到 800 × 600 首帧并刷新，文件往返通过。禁用服务端文件权限后，客户端停用文件通道，桌面仍可刷新 |

x11vnc、Windows 原生服务和 Wine 下的 WinVNC 均测试了单连接和独立下载。每种模式传输 9 个文件，大小覆盖 0、1、8192、8193、65536 和 1048576 字节。4 个 8193 字节文件分别使用英文、中文、英文带逗号、中文带逗号的名称。上传后下载的 SHA-256 均与原件一致。另验证了改名、删除以及下载不存在的文件后刷新桌面。

原生 Windows 复测使用独立的临时服务和便携配置，仅监听本机回环。WinVNC 在控制台会话中提供桌面。服务端日志确认 5 条连接都先选择 Type 17，再选择 VncAuth，其中独立下载另建一条连接，未回退。18 次文件往返均核对了原件、服务端磁盘文件和下载件的 SHA-256。仅大小写不同的同名上传被拒绝，原文件保持不变。关闭服务端文件权限后，客户端停用文件通道，桌面仍可刷新。

Wine 默认 POSIX 环境下，带中文的目标名在上传最后改名时失败。改用 `C.UTF-8` 后原用例及上述对照组均通过。WinVNC 限制文件根目录时，列出盘根被拒绝，直接进入允许的测试目录成功。

### 纯 Go RFB 协议回归

以 `2853585` 为基线，用 Go 的 `-overlay` 在仓库外运行旧协议测试，另在仓库内运行按规范编写的新测试。macOS arm64、Linux amd64 的全量测试、竞态检测、静态检查和构建通过。macOS 原生窗口通过 SSH 隧道连接 4K x11vnc，验证首帧、键鼠、缩放和文件列表。此次未复测 Windows、Linux GTK 窗口和真实 Apple 屏幕共享。

在隔离的 Xvfb 桌面上使用 x11vnc 0.9.17、RFB 3.6 和 `-shared -ultrafilexfer`，Linux 客户端走回环连接。初测发现 Tight 纯色填充宽度达到 3295 像素，已按画面边界处理并覆盖该用例。单连接、独立下载两种模式都完成了 0 字节到 100 MiB 的七组文件往返，原件、服务端和下载件的 SHA-256 一致。压缩文件、拒绝下载、取消后继续刷新均通过。

下面是 4K 桌面传输 100 MiB 随机文件的单轮记录。回显指发送键鼠事件后，客户端首次收到终端区域变化的时间。冷启动指每次先重启隔离的 x11vnc，再连接和传输。

| 条件 | 上传 / 下载耗时 | 上传 / 下载期间回显 |
| --- | --- | --- |
| 新版，单连接 | 4.23 / 29.14 秒 | 72 / 560 毫秒 |
| 新版，沿用上一轮服务开启独立下载 | 4.45 / 24.88 秒 | 40 / 5581 毫秒 |
| 基线，冷启动独立下载 | 3.80 / 29.88 秒 | 上传结束前未收到 / 1328 毫秒 |
| 新版，冷启动独立下载 | 3.79 / 29.80 秒 | 上传结束前未收到 / 1339 毫秒 |
| 新版，冷启动独立下载，服务端加 `-speeds lan` | 3.86 / 32.49 秒 | 705 / 582 毫秒 |

在当时的冷启动测试中，独立下载模式下两个版本均未通过上传回显断言。后续修复见 [4K 连续传输与回显](#4k-连续传输与回显)。等待首帧再开第二条连接、上传期间输入后追加增量请求均未解决，未合入这两项试验。服务端参数只做了一轮验证，仍需在实际网络下复测。

## 性能数据

### 上传写入阻塞与画面回显

以 `2a38df5` 为基线。Linux amd64 客户端与 x11vnc 0.9.17 同机运行，使用独立的 3840 × 2160 Xvfb 和 `-shared -ultrafilexfer`。每个版本分别测单连接和独立下载各三轮，每轮冷启动，先上传再下载同一份 100 MiB 随机文件。12 轮原件、远端文件和下载件的 SHA-256 均一致。

X11 窗口每 75 毫秒更新一行文字，每 250 毫秒发送一组按键、抬键、移动、点击和释放。每次按键和点击都有独立标记。从输入入队计时，到达指 X11 窗口收到事件，回显指客户端收到重绘通知并读到对应标记，不含显示器延迟。下表为基线 → 本轮，按键 / 点击，单位为毫秒。先算每轮 P95，再取三轮中位数。

| 场景 | 速度（MiB/s） | 到达 P95 | 回显 P95 |
| --- | ---: | ---: | ---: |
| 默认上传 | 25.36 → 25.60 | 4.41 / 309.31 → 5.73 / 303.12 | 1488.79 / 1488.79 → 1488.87 / 1488.87 |
| 默认下载 | 3.56 → 3.54 | 0.58 / 250.68 → 0.61 / 250.73 | 501.35 / 513.93 → 509.79 / 517.83 |
| 开启独立下载后上传 | 25.70 → 25.77 | 1.71 / 265.63 → 5.71 / 277.28 | 1456.43 / 1456.42 → 1458.58 / 1458.57 |
| 独立下载 | 3.76 → 3.76 | 1.34 / 251.06 → 1.26 / 250.98 | 638.30 / 638.29 → 534.17 / 534.17 |

两版各 757 组输入全部到达并回显。基线在传输结束前回显了 743 次按键和 740 次点击，本轮均为 744 次。默认模式变化小，独立下载回显在这组测试中有所改善。每轮上传只有 16 组输入，P95 就是最慢一次。测试了输入后短暂停发和增大上传批次，两者均未稳定降低回显延迟，保留原有节奏。该版本 x11vnc 的 `check_filexfer` 会集中处理约半秒的文件事件，仍可能推迟桌面扫描。

另测了**写入阻塞时的画面交付**。在上传到 1 MiB 时发一组键鼠输入，随后让下一次文件块写入持有发送锁 2 秒。真实服务端仍可发送画面。每版在临时副本中记录三轮，取阻塞期间第一帧从解码完成到通知重绘的耗时。旧版三次为 1022、1595、1740 毫秒，新版为 0.033、0.030、0.031 毫秒。

该帧可能还没有本次输入的标记。上述三轮的按键端到端回显中位数为 2529 → 2605 毫秒，新版最慢 4608 毫秒。另各测三轮不记录内部时间戳，中位数为 2525 → 2528 毫秒。已解码画面可以先交给界面，同一连接上的新请求和后续键鼠仍要等当前写入完成。

回归验证包括以下几项。

- 在上传包持有发送锁时发送新画面，旧版等待重绘超时，新版在解除阻塞前即可读到新像素。模拟半包写入超时，旧版还能读到后续键盘报文，新版对端直接读到 EOF。可运行 `go test -race -count=20 -run 'TestDesktopDuringBlockedWrite|TestQueuedResizeKeepsFullRefresh' ./internal/session`。
- 两种连接模式均通过真实服务端的 0 字节到 100 MiB 文件、中文路径、目录往返、重名、改名、删除和取消后桌面操作。模拟对端另覆盖超限文件头、等长改写、压缩块断线、重连核对和过期目录选择。
- macOS arm64 和 Linux amd64 的全量测试、竞态检测、静态检查、关闭 CGO 的核心测试和原生构建通过。两平台原生窗口验证了目录编辑、条目变化和自动重连。Linux GTK 程序在 Xvfb 下使用 xdotool 发送 Shift+Tab、CapsLock、NumLock 和小键盘小数点，回环服务端收到相应的按下与释放。滚动偏移和手动剪贴板去重使用 NSGo 模拟环境验证。

### 下载积压与输入回显

以 `6c9f26f` 为基线。Linux amd64 客户端与隔离的 x11vnc 0.9.17 同机运行，4K 桌面每 75 毫秒滚动一次。每种模式各做三轮冷启动，先上传再下载 100 MiB 随机文件，每 250 毫秒发一组按键、抬键、移动、点击和释放。单连接再下载一次，收到首个 8 KiB 后用进度回调暂停写入 1.5 秒，模拟磁盘阻塞。采样窗口按每次按键和点击分别画标记，统计到 X11 应用收到事件和客户端读到对应像素的时间。

下表按基线 → 本轮排列，速度单位为 MiB/s。延迟单位为毫秒，斜线两侧依次为按键和点击。先在每轮计算 P95，再取三轮中位数。首轮有部分时间与其他验收重叠，数据用于比较本次负载下的表现。

| 场景 | 速度 | 输入到达 P95 | 画面回显 P95 |
| --- | ---: | ---: | ---: |
| 默认上传 | 25.02 → 25.32 | 43.8/395.1 → 4.2/308.2 | 1078.5/1078.5 → 1486.2/1486.2 |
| 默认下载 | 3.48 → 3.50 | 2.4/250.9 → 1.9/250.9 | 516.0/529.8 → 518.5/524.6 |
| 默认下载，首块后暂停写入 1.5 秒 | 3.38 → 3.49 | 1.0/251.0 → 2.1/251.0 | 989.6/989.6 → 779.4/779.4 |
| 开启独立下载后上传 | 25.40 → 25.47 | 3.3/280.2 → 1.4/274.8 | 1462.8/1462.8 → 1456.0/1456.0 |
| 独立下载 | 3.71 → 3.72 | 1.7/251.5 → 1.5/251.1 | 541.3/544.7 → 537.9/540.8 |

- 默认上传累计七轮，回显 P95 中位数从 1079 升至 1488 毫秒，两版单次最慢分别为 1494 和 1493 毫秒。按相同比例将发送间隔从每 128 KiB 等待 4 毫秒改为每 256 KiB 等待 8 毫秒、每 512 KiB 等待 16 毫秒，均未稳定改善，保留原设置。另一次先传小文件再上传 100 MiB 的独立下载模式回归中，按键回显用时 2.20 秒。上传时偶发长延迟的原因仍待定位。
- 独立下载累计五轮。中间版本沿用 650 毫秒测速等待时，按键和点击回显 P95 中位数均为 738 毫秒。最终采用 550 毫秒，五轮 P95 中位数为 538 和 541 毫秒，接近基线的 541 和 545 毫秒。最慢回显的中位数从 1490 降至 1389 毫秒。540 组输入全部收到并回显，529 组在下载结束前回显。
- 暂停写入时，三轮最慢回显的中位数从 1502 降至 1032 毫秒。新版此项 347 组输入中有 341 组在下载完成前回显。表内当前版本共发送 1113 组输入，均已收到并回显。其中 1089 次按键和 1087 次点击在传输结束前回显。正常单连接下载变化很小。上传每轮只有 16 至 17 组输入，P95 即该轮最慢一次。
- 另用 32 MiB 随机文件持续阻塞写入。接收队列容纳 1024 个报文，满后同一轮积压共用 100 毫秒等待时间。实测 2.68 秒后文件通道停用，解除阻塞前后两组键鼠均可操作，分别在 357 和 536 毫秒内回显。本机未留下目标或临时文件。
- 同目录 100 个小文件逐个核对内容，上传耗时中位数从 2.76 秒降到 1.00 秒。范围分别为 0.75 至 2.76 秒、0.44 至 1.66 秒。目录请求数仅统计目标目录，从 200 次降至 2 次。
- Linux GTK 原生窗口另测一次 4K、100 MiB 往返。单连接上传和下载回显分别为 1039、132 毫秒，独立下载模式为 131、1222 毫秒。两种模式均在任务结束前收到按键回显，三份哈希相同。这些数据不含实体显示器延迟。

### 4K 连续传输与回显

以 `2ccfa96` 为基线。Linux amd64 客户端与隔离的 x11vnc 0.9.17、LibVNCServer 0.9.15 同机运行。每轮冷启动 3840 × 2160 的 Xvfb，使用 `-shared -ultrafilexfer`，不设 `-speeds`。终端每 75 毫秒滚动一次。先上传再下载 100 MiB 随机文件，核对原件、服务端文件和下载件的 SHA-256。

单连接和独立下载模式各测三轮。每 250 毫秒发送按键、抬键、移动、左键按下和释放。临时 X11 测试窗口为每次按键和点击绘制独立标记。到达时间计至 X11 应用收到事件，回显时间计至客户端读到对应像素，均从输入入队开始计算。下表为独立下载模式，取三轮指标的中位数。P95 在每轮内分别计算，不含实体显示器延迟。

| 指标 | 基线 | 本轮 |
| --- | ---: | ---: |
| 下载中按键回显 P95 | 4549 ms | 541 ms |
| 下载中点击回显 P95 | 4549 ms | 541 ms |
| 下载中按键 / 点击到达 P95 | 2 / 252 ms | 2 / 251 ms |
| 下载耗时 / 速度 | 23.67 s / 4.23 MiB/s | 26.75 s / 3.74 MiB/s |
| 上传中按键 / 点击回显 P95 | 1455 / 1455 ms | 1456 / 1456 ms |
| 上传耗时 | 3.84 s | 3.93 s |

本轮独立下载三轮共 322 组下载输入，全部收到并回显。下载结束前已看到 318 次按键和 317 次点击，其余在结束后出现。下载速度下降约 12%，上传回显仍可能超过一秒。

默认单连接下，100 MiB 下载耗时从 28.61 秒变为 28.71 秒，按键和点击回显 P95 的中位数均从 528 毫秒变为 522 毫秒，变化很小。新版三轮 P95 分别为 777、515 和 522 毫秒，345 组下载输入全部回显。上传用时从 3.83 秒变为 3.94 秒，回显 P95 从 1482 毫秒变为 1492 毫秒。单连接不使用下述测速处理。

[x11vnc 测速](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/rates.c#L453-L593)可能在传输结束后继续等待画面请求。收到有效文件头后，仅在独立下载期间和结束后 1 秒内允许启动计时，结束后画面恢复即停止计时。若按键或鼠标按下、释放后 550 毫秒内没有画面更新，辅助连接最多请求 8 次低色深更新，每条连接只触发一轮。像素直接跳过，不分配第二份桌面。普通的[文件处理循环](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/screen.c#L4010-L4048)仍可能推迟屏幕扫描。550 毫秒仅为启动条件，实际回显可能更慢。

模拟对端覆盖独立下载失败后继续使用主连接、分辨率变化后请求全帧、超长剪贴板拒发、重连与文件核对。独立通道取消后重新列目录并用主连接下载也在真实服务端通过。下方 Linux 脚本用于复测文件往返和传输中回显，不包含上述多次采样的临时窗口。

### 文件压缩对照

macOS arm64 客户端通过禁用压缩的 SSH 隧道连接远端 Debian 13 测试机。服务端使用 x11vnc 0.9.17、LibVNCServer 0.9.15、RFB 3.6 和独立的 1920 × 1080 Xvfb 桌面。旧版 `e011cd0` 与新版 `573100f` 交替运行三轮。测试使用两个提交的临时副本，只在协议读写处增加文件块计数。

每轮分别上传 32 MiB 模拟访问日志和随机二进制数据，下载对应文件的前 4 MiB。按原始字节数除以完整操作耗时计算速度，取三轮中位数。两版使用相同内容，每次均核对 SHA-256。新版日志上传每轮压缩了全部 4096 块，下载压缩了全部 512 块，文件数据量分别减少 77.3% 和 77.4%。随机数据全部使用原始块。

上传每 100 ms、下载每 200 ms 发送一组按键、指针移动和左键点击。远端 X11 窗口记录事件到达时间，并为每次按键和点击绘制独立标记。到达延迟用每次传输前后校准的两端时钟估算，误差约数毫秒。回显从输入入队计到本机解码出对应像素，包括传输结束后才出现的回显，不含 GUI 绘制和物理屏幕刷新。

下表各格为旧版 → 新版。延迟单位为 ms，按同场景三轮的全部输入取中位数。24 次传输中共发送 986 组输入，未发现丢失的按键、移动、点击或释放事件。空闲时两版的按键回显中位数均约 43 ms。

| 场景 | 速度 (MiB/s) | 输入组数 | 收到按键 | 指针移动 | 左键按下 | 按键回显 | 点击回显 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 日志上传 | 6.50 → 19.95 | 137 → 48 | 341 → 5.5 | 341 → 5.6 | 438 → 106 | 728 → 405 | 748 → 405 |
| 日志下载 | 0.358 → 1.983 | 167 → 31 | 7.4 → 5.7 | 8.0 → 5.9 | 8.3 → 8.0 | 5349 → 589 | 5349 → 589 |
| 随机数据上传 | 6.58 → 6.51 | 134 → 135 | 335 → 342 | 335 → 342 | 428 → 434 | 687 → 772 | 687 → 784 |
| 随机数据下载 | 0.357 → 0.357 | 167 → 167 | 5.5 → 5.7 | 5.6 → 5.9 | 205 → 101 | 5490 → 5402 | 5490 → 5402 |

日志上传和下载速度分别达到旧版的 3.07 倍和 5.54 倍。下载日志时按键回显 P95 从 10.16 s 降至 1.37 s，但左键按下到达远端的 P95 从 86 ms 升至 208 ms。随机数据下载时两版的左键到达 P95 都约 208 ms，回显 P95 都接近 10 s。点击常与下一组输入一起到达，中位数受采样间隔影响，不能据此认定点击响应稳定改善。

**大文件下载仍有明显回显延迟。** 单独用新版下载完整的 32 MiB 日志，4096 块全部压缩，耗时 20.75 s（1.54 MiB/s），SHA-256 一致。103 组输入中，按键到达远端的中位数为 6.1 ms，按键和点击的画面回显中位数却达 7.04 s，P95 为 14.43 s。此项仅测一次，未计入上表。结果反映本次跨机链路与服务端的共同表现。

### 独立下载对照

在同一台测试机上开启 `-shared`，沿用上面的采样方法。对比 `573100f` 的单连接与基于它的工作区版本开启「高级选项 → 独立下载连接」。两组都启用 zlib，经同一条 SSH 隧道各测三轮。下载计时包含文件请求及首次下载的权限探测，不含建立桌面连接。共 12 次下载，SHA-256 全部一致，960 组按键、移动、点击、释放及对应画面标记均收到。

表中为单连接 → 独立下载。速度取三轮中位数，按键和点击回显分别取所有输入的中位数和 P95，单位为秒。

| 文件 | 速度 (MiB/s) | 按键回显（中位数 / P95） | 点击回显（中位数 / P95） | 下载结束前已回显的按键 |
| --- | ---: | ---: | ---: | ---: |
| 32 MiB 日志 | 1.538 → 1.526 | 7.11 / 14.51 → 1.40 / 1.84 | 7.11 / 14.51 → 1.40 / 1.84 | 227/312 → 312/315 |
| 4 MiB 随机数据 | 0.356 → 0.362 | 5.31 / 10.20 → 1.35 / 1.63 | 5.31 / 10.20 → 1.35 / 1.63 | 62/167 → 164/166 |

改善主要体现在画面回显。下载日志时，按键和移动到达远端的中位数分别为 5.8 → 6.3 ms 和 6.0 → 6.8 ms，变化在时钟误差内。左键按下的中位数为 9.7 → 9.1 ms，P95 为 207 → 208 ms。随机数据的左键 P95 从 188 ms 升至 205 ms，点击仍可能延至下一次输入。

[LibVNCServer 会连续发送文件块](https://github.com/LibVNC/libvncserver/blob/LibVNCServer-0.9.15/src/libvncserver/rfbserver.c#L1445-L1540)，同一连接中后发的图像无法越过这些数据。独立下载将文件块移出桌面连接，并在发送输入后额外请求增量画面，间隔至少 100 ms。[x11vnc 处理文件传输时](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/screen.c#L4010-L4048)仍可能推迟屏幕扫描。

**单独验证 SSH 隧道的影响。** 另用本地测试转发器接收同一地址的两条连接，分别通过两条独立的 SSH 连接转发到同一台 x11vnc。开启独立下载，三轮 32 MiB 日志下载速度中位数为 1.522 MiB/s。315 组输入中，按键回显中位数为 67.5 ms，P95 为 563 ms，点击回显中位数为 68.2 ms，P95 为 589 ms。此项改变了外部传输条件，未计入上表。FerryVNC 不会自动建立 SSH 隧道。

本次 macOS arm64 和 Linux amd64 均通过全量 Go 测试、静态检查、竞态检测与原生构建。已校验 DMG、DEB、Arch 包、AppImage 和 zsync 文件。macOS 的 NSGo 默认套件通过 61 项，另两项在隔离环境单独通过。单连接和独立下载均完成六种大小及可压缩文件的往返，三份哈希一致，拒绝与取消下载后桌面仍能刷新。独立下载还通过模拟选择器的中文文件往返和原生窗口的首帧、键鼠、缩放及目录浏览测试。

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

- 客户端在每个 8 KiB 上传块前优先发送待处理输入。启用文件传输并连接 RFB 3.6 时，直连 TCP 发送缓冲由当时的 32 KiB 进一步缩小到 8 KiB。实际缓冲受操作系统和隧道影响，高延迟链路上可能降低上传速度。
- 客户端保留完整远端画面，只为变化的图块生成快照，每秒最多提交 30 次。原始比例下只准备可见区域和周围一圈图块，滚动时从本地读取最新像素。

### 上传拥塞与画面转换

在仓库根目录运行以下两项测试，无需 x11vnc。

```sh
go test -v -count=3 -run '^TestInputDuringCongestedUpload$' ./internal/session
go test -run '^$' -bench BenchmarkFrame4K -benchtime=600ms -benchmem ./internal/display
```

拥塞测试的接收端读完第一个块后暂停 80 ms，随后每 8 ms 读取一个 8 KiB 块。测试检查按键和鼠标的五个事件是否按顺序到达，并记录排在前面的文件数据量和总等待时间。下表依次为早期版本、32 KiB 缓冲和本轮 8 KiB 缓冲，每组取三次的中位数。这里测的是受控拥塞下的输入排队，实际画面回显另见 [4K 连续传输与回显](#4k-连续传输与回显)。

| 运行环境 | 文件排队量 | 收齐按下、抬起和拖动事件 |
| --- | ---: | ---: |
| macOS arm64 | 760 → 344 → 32 KiB | 890 → 384 → 36 ms |
| Linux amd64 | 2424 → 176 → 104 KiB | 2499 → 182 → 107 ms |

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

最后一条需要原生 C 编译器。命令使用 POSIX shell 语法。未配置隔离环境时，`TestX11VNCRoundTrip` 和 `TestX11VNCDesktop` 会跳过。

桌面界面测试位于 `./internal/ui/desktop`。设备中心测试使用临时配置或内存数据。双窗口测试在本机回环地址启动两个模拟会话，验证独立刷新、窗口复用、单独断开、中心隐藏与恢复，以及后台连接失败时保留其他编辑草稿。剪贴板隔离使用模拟剪贴板。

```sh
go test -count=1 -run 'TestDevice|TestSessionWindow|TestClipboardAcrossSessionWindows' ./internal/app ./internal/ui/desktop
go test -count=1 -run 'TestConnectionLibrary|TestConnectionAppearance|TestCancelEditFavorite|TestEditFavorite' ./internal/ui/desktop
go test -count=1 -run 'TestShift|TestConnectRetry|TestAutoReconnect|TestFilePanel|ReviewAfterReconnect|TestDesktop|TestReadOnlyDesktop|TestAutomaticClipboard|TestTouchpadWheel|TestInterrupted|TestCanceledBatch|TestDeleteRefreshFailed' ./internal/ui/desktop
go test -count=1 -run 'Clipboard|SeparateDownload|Probe|Folder|StalledDownload|CursorAlone|Backlog|UploadBatch' ./internal/session ./internal/uvft
```

在 macOS 上运行原生界面测试，可查看设备卡片、列表、详情、独立窗口、连接表单、身份确认和文件面板的截图。测试使用本机模拟服务器，截图中的远程画面为空白。

```sh
go tool nsgo test -target macos -screenshots .nsgo/test/screenshots/redesign ./internal/ui/desktop
```

以下命令仅检查共享逻辑能否为移动端编译，不包含手机界面或设备测试。

```sh
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./internal/app ./internal/display
GOOS=ios GOARCH=arm64 CGO_ENABLED=0 go build ./internal/app ./internal/display
```

### 认证方式与凭据

以下测试使用本机模拟服务端和内存凭据库，检查旧收藏默认值、手动认证限制、Type 17 后的二次选择、TLS 子类型、RA2 登录类型与连接信息。另验证认证被拒时不保存密码、变更认证方式后不复用凭据，以及移除最后一个使用该密码的收藏后删除密码。

```sh
go test -race -count=1 -run 'Test(ProfileAuthentication|AuthenticationPicker|Manual|Password|RememberedLogin|DevicePasswordPreference|QuickConnectRememberPassword|SessionWindowRememberedDevice|SessionInfo|SessionNegotiation|VeNCrypt|RA2)' ./internal/app ./internal/rfb ./internal/ui/desktop
```

### TLS 自动协商

以下测试在本机模拟 VeNCrypt 服务，无需配置远端。确认受信证书可直接连接，不受信任时可取消或仅本次继续，重连会重新提示。确认后通过 [Go TLS 的 VerifyConnection](https://pkg.go.dev/crypto/tls#Config) 核对服务器证书指纹。证书被替换或只能使用明文时，重试必须失败。严格模式禁止临时信任。

```sh
go test -count=1 -run 'TestIdentityDecision|TestCertificate|TestVeNCrypt|TestDialFallback|TestSeparateDownloadOption' ./internal/app ./internal/ui/desktop ./internal/rfb
go tool nsgo test -target macos -run TestCertificateConfirmation ./internal/ui/desktop
```

### 代理连接

macOS arm64 和 Linux amd64 均通过 Go 全量测试、竞态检测、静态检查与构建。macOS 原生界面另通过连接方式切换、SSH 首连提示与取消、代理下 TLS 重连、证书确认和普通 VNC 连接五项测试。此轮未复测 Linux GTK 窗口和 Windows。

本机回环测试覆盖匿名和密码 SOCKS5、SSH 密码和加密私钥、Unix SSH Agent、取消和超时。SSH 首次连接与换钥均须在登录前确认，已确认的指纹下次直接通过。取消换钥保留原指纹，已撤销的密钥拒绝连接。界面测试检查收藏不含密码，证书确认重连仍走代理并使用 VNC 主机名。独立下载测试检查两次拨号的目标一致，失败时不会绕过代理。真实代理下的大文件传输和键鼠延迟仍待实测。

```sh
go test -count=1 -run 'TestProxy|TestSOCKS5|TestSSH|TestSeparateDownloadDialFailure' ./internal/app ./internal/ui/desktop ./internal/proxy ./internal/session
go tool nsgo test -target macos -run 'TestProxyForm|TestSSHHostConfirmation|TestSOCKS5CertificateConfirmation' ./internal/ui/desktop
```

### Linux 隔离测试

[测试脚本](../scripts/test-x11vnc.sh) 会发送键鼠事件并写入文件。使用一次性 Linux 环境和非特权账号，准备支持 SSL 的 x11vnc、GnuTLS 运行库、Xvfb、xauth、xterm、xdotool、openssl 和 coreutils。原生 GTK 测试另需 GTK、dbus-run-session 和 GNU time。脚本创建独立显示、临时口令、聚焦的终端、回环服务和测试目录，退出时清理。

```sh
scripts/test-x11vnc.sh
FERRY_SCREEN=3840x2160 FERRY_TEST_SEPARATE_DOWNLOADS=1 scripts/test-x11vnc.sh
GDK_BACKEND=x11 GSK_RENDERER=cairo FERRY_UI_LARGE=1 scripts/test-x11vnc.sh
GDK_BACKEND=x11 GSK_RENDERER=cairo FERRY_UI_LARGE=1 FERRY_SCREEN=3840x2160 scripts/test-x11vnc.sh
```

前两条分别运行单连接和 4K 独立下载。覆盖七种大小、中文文件夹、空目录、重名跳过、改名、拒删非空目录、文件与空目录删除，以及模拟选择器测试。设置 `FERRY_TEST_LARGE=0` 可跳过协议层的 100 MiB 样例。后两条切换到原生 GTK 测试，分别使用 1080p 和 4K 远端画面，固定上传、下载各 100 MiB。每个方向都要求在 5 秒内且任务仍在进行时观察到回显。

### 已有隔离服务

仅对专用测试桌面和可写的临时目录运行。服务端开启 `-ultrafilexfer` 并只监听回环地址，跨机使用已建立的加密隧道。下列地址和路径是示例。客户端口令文件只允许本人读取，内容为测试用明文口令，与服务端 `-rfbauth` 文件格式不同。不要把口令写到命令行或提交到仓库。

```sh
export FERRY_TEST_ADDR=127.0.0.1:5909
export FERRY_TEST_REMOTE_DIR=/tmp/ferry-test
export FERRY_TEST_PASSWORD_FILE="$HOME/.config/ferry-test/client"
FERRY_TEST_REQUIRED=1 go test -v -count=1 -timeout 5m ./internal/session -run '^TestX11VNCRoundTrip$'
```

- 三个连接参数只设置一部分会报错。`FERRY_TEST_REQUIRED=1` 让协议用例在缺少配置时失败。查看输出，确认目标测试实际运行并通过。
- 默认测试单连接。仅在隔离服务允许 `-shared` 时设置 `FERRY_TEST_SEPARATE_DOWNLOADS=1` 复测独立下载。协议和窗口测试均支持此开关，原生窗口命令需在包路径前加入 `-env FERRY_TEST_SEPARATE_DOWNLOADS=1`。
- 直连默认测六种大小。设置 `FERRY_TEST_LARGE=1` 加测 100 MiB。设置 `FERRY_TEST_ECHO=1` 时，远端顶部 400 像素内需有聚焦且启用回显的终端。
- 协议测试在远端新建随机子目录。仅当客户端能直接访问服务端同一路径时才设 `FERRY_TEST_SHARED=1` 自动核对三份哈希。否则在服务端对日志中列出的文件运行 `sha256sum`，与客户端结果比较。核对后清理本次测试文件。

### 窗口与文件面板

复用上面的地址和口令文件，另为 `FERRY_UI_DIR` 指定服务端已存在的专用空目录。缺少 `FERRY_UI_ADDR` 时窗口测试跳过，缺少 `FERRY_UI_DIR` 时只测桌面。第一条 Go 命令使用模拟选择器，实际上传再下载 `中文,测试.bin`，复跑前应更换空目录。第二条命令需要已解锁的 macOS 图形会话，用于检查首帧、键鼠、原始比例和文件列表。

```sh
export FERRY_UI_ADDR="$FERRY_TEST_ADDR" FERRY_UI_DIR=/tmp/ferry-ui-test
go test -v -count=1 -run '^TestX11VNCDesktop$' ./internal/ui/desktop
go tool nsgo test -target macos -run TestX11VNCDesktop \
  -env FERRY_UI_ADDR="$FERRY_UI_ADDR" -env FERRY_UI_DIR="$FERRY_UI_DIR" \
  -env FERRY_TEST_PASSWORD_FILE="$FERRY_TEST_PASSWORD_FILE" ./internal/ui/desktop
```

在已登录的 Linux Wayland 会话中，保留 `WAYLAND_DISPLAY` 和 `XDG_RUNTIME_DIR`，复用上面的 `FERRY_UI_ADDR`、`FERRY_UI_DIR` 和口令文件。

```sh
env -u DISPLAY GDK_BACKEND=wayland go tool nsgo test -target linux \
  -run TestX11VNCDesktop -timeout 5m \
  -env FERRY_UI_ADDR="$FERRY_UI_ADDR" -env FERRY_UI_DIR="$FERRY_UI_DIR" \
  -env FERRY_TEST_PASSWORD_FILE="$FERRY_TEST_PASSWORD_FILE" ./internal/ui/desktop
```

原生窗口命令默认只查看目录。在包路径前加入 `-env FERRY_UI_LARGE=1` 可测试 100 MiB 往返。请在独立远端显示的顶部 400 像素内聚焦一个回显终端，并在核对哈希后清理远端随机文件。Windows 原生界面测试应在已登录的交互桌面进行，SSH 后台会话无法可靠捕获窗口像素。
