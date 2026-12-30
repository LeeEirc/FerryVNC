# x11vnc 参数与配置指南

[返回 FerryVNC 使用指南](GUIDE.md#文件传输) · [原生 TLS](#原生-tls-文件传输) · [参数速查](#参数速查) · [从零配置](#从零配置) · [验证与排错](#验证与排错)

## 已有 x11vnc 服务

如果已能连接桌面，保留原有的显示、认证和网络设置，按需要在服务的启动命令中补齐以下参数。

| 希望使用的功能 | 启动参数 | FerryVNC 连接前的设置 |
| --- | --- | --- |
| 仅操作桌面 | 无需文件传输参数 | 直接连接，不打开「文件」即可 |
| 浏览目录、上传和下载 | `-ultrafilexfer` | 新建连接默认开启「UltraVNC 文件传输」 |
| 原生 TLSVNC 或 X509VNC 文件传输 | `-ultrafilexfer -ssl server.pem -vencrypt force -anontls never` | 勾选「UltraVNC 文件传输」和「x11vnc 文件传输兼容」 |
| 大文件下载时减少画面延迟 | `-ultrafilexfer -shared` | 展开「高级选项」，勾选「独立下载连接」 |

已有收藏沿用保存的设置。若收藏中关闭了「UltraVNC 文件传输」，需手动开启才能使用文件功能和独立下载。

修改启动配置后，在可以中断当前桌面连接时重启该服务。若已配置所需参数，直接在 FerryVNC 中重新连接即可。不要在同一端口再启动一个 x11vnc。

**独立下载默认关闭。** 开启时，FerryVNC 用同一组凭据登录同一主机和端口两次。画面、键鼠、目录浏览和上传走第一条连接，第二条连接用于下载，平时不请求画面。独立下载进行中或刚结束时，若输入后画面长时间未更新，客户端可能在第二条连接上短暂请求低色深画面，以便 x11vnc 完成[链路测速](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/rates.c#L453-L593)。这些像素直接丢弃，不会显示。无需另填下载地址或开放新端口。

请先确认服务允许[共享桌面](https://www.rfc-editor.org/rfc/rfc6143.html#section-7.3.1)，否则第二次登录可能失败或断开原连接。已实测通过的组合为 x11vnc 0.9.17 和 LibVNCServer 0.9.15，其他版本可按下文验证。

## 原生 TLS 文件传输

x11vnc 0.9.17 同时启用 `-ssl` 和 `-ultrafilexfer` 时，VeNCrypt 会向客户端声明 RFB 3.8。只有确认服务端是已开启文件传输的 x11vnc 时，才勾选「高级选项 → UltraVNC 文件传输 → x11vnc 文件传输兼容」。该选项默认关闭，随设备保存，切换登录方式时保留。标准 RFB 3.3、3.7、3.8 会话都可手动指定该文件协议。登录认证成功后，客户端在首次浏览、上传或下载时向服务器查询文件权限。独立下载连接会单独查询权限。若服务器明确拒绝，客户端停用该连接的文件功能。

在目标 X11 会话中使用普通账号启动服务。以下示例假设已有 VNC 密码文件及专用 PEM 文件，后者包含服务器私钥和证书。私钥留在服务端。仅在需要远程连接的接口上监听，并按实际环境配置访问范围。

```sh
x11vnc -norc -display "$DISPLAY" -rfbport 5904 \
  -rfbauth "$HOME/.vnc/ferry.passwd" -ssl "$HOME/.vnc/server.pem" \
  -vencrypt force -anontls never -ultrafilexfer -shared -forever -noprimary
```

- **X509VNC**　客户端用 TCP 直连证书列出的域名或 IP，启用「仅允许受信任的 TLS 连接」。使用私有 CA 时导入签发服务器证书的 CA 公钥证书。支持独立下载，第二条连接同样校验证书。
- **TLSVNC**　仅在可信网络或已验证的 SSH 隧道中使用。选择 TLSVNC，确认服务器身份无法验证的提示。文件与画面共用同一连接。服务端的 `-anontls never` 关闭旧的 ANONTLS 握手，仍可通过 VeNCrypt 协商 TLSVNC。

命令行使用 `--x11vnc-files`，例如下面的私有 CA 连接。这个选项只影响文件协议，实际认证方式由协商结果决定。

```sh
ferryvnc desktop.example.com:5904 --ca-file /path/to/desktop-ca.pem --x11vnc-files
```

连接后在「连接信息」确认 RFB 3.8、x11vnc 兼容和实际认证方式。只读模式和关闭文件传输的会话均不发送文件请求。

## 参数速查

| 参数 | 作用与注意事项 |
| --- | --- |
| `-ultrafilexfer` | 启用 UltraVNC 文件传输，等效于 `-rfbversion 3.6 -permitfiletransfer`。FerryVNC 识别到这个历史版本后，在首次打开文件面板时查询权限。`-tightfilexfer` 使用另一种扩展，不能替代。 |
| `-shared` | 允许多个客户端同时连接同一桌面。独立下载需要此能力。避免与 `-noshared` 或 `-nevershared` 混用。 |
| `-forever` | 客户端断开后继续监听，建议常驻服务使用。独立下载不强制要求此参数，单独使用它也不会开启共享。 |
| `-noprimary` | 忽略 X11 中仅用鼠标选中的文本，仍转发通过「复制」写入的剪贴板内容。需要同步选区时可省略。 |
| `-display "$DISPLAY"` | 选择要共享的 X11 桌面，例如 `:0` 或 `:1`。在目标桌面的终端中读取这个值。 |
| `-auth 文件路径` | 指定访问 X11 桌面所需的授权文件。以桌面用户在该会话内启动时通常可省略。 |
| `-rfbport 5900` | 设置服务端的 VNC 监听端口。修改后，SSH 转发的目标端口也要相应调整。 |
| `-localhost` | 仅接受来自服务端本机的连接。远程访问时配合 SSH 隧道使用。 |
| `-storepasswd 文件路径` | 交互式设置 VNC 密码并写入指定文件，完成后退出。 |
| `-rfbauth 文件路径` | 启动时读取 `-storepasswd` 生成的密码文件。`-passwdfile` 读取的是不同格式的文本文件。 |

详见 x11vnc 的[共享与连接生命周期](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/help.c#L457-L467)、[文件传输参数](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/help.c#L541-L556)和[密码文件说明](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/help.c#L2702-L2709)。可运行 `x11vnc -help` 核对本机版本支持的选项。

## 从零配置

以下示例假设远端 Linux 已安装 x11vnc，已登录 X11 桌面，本机可以通过 SSH 访问远端。**文件读写使用运行 x11vnc 的账号权限。** 请使用权限受限的普通账号，避免以 root 身份启用文件传输。

### 1. 在远端桌面的终端启动 x11vnc

首次使用时设置专用 VNC 密码。已有密码文件可跳过这一步，并在启动命令中换成现有文件路径。[传统 VNC 认证](https://www.rfc-editor.org/rfc/rfc6143.html#section-7.2.2)在 FerryVNC 中只使用密码的前 8 个字节，请勿复用系统密码。

```sh
mkdir -p "$HOME/.vnc"
x11vnc -storepasswd "$HOME/.vnc/ferry.passwd"
chmod 600 "$HOME/.vnc/ferry.passwd"
```

在同一终端启动服务，保留窗口。若只需单连接文件传输，去掉 `-shared` 即可。

```sh
x11vnc -display "$DISPLAY" -localhost -rfbport 5900 \
  -rfbauth "$HOME/.vnc/ferry.passwd" \
  -ultrafilexfer -shared -forever -noprimary
```

### 2. 选择 SSH 连接方式

**内置 SSH** 适用于 SSH 和 x11vnc 在同一台服务器的本例。在 FerryVNC 的「高级选项」中选择 [SSH](GUIDE.md#代理连接)，填写 SSH 服务器、端口和登录信息。上方 VNC 主机填 `127.0.0.1`，端口填 `5900`。首次连接出现 SSH 指纹提示时，核对后点击「信任并保存」。无需运行下方的转发命令。

**手动转发** 适用于需要系统 SSH 配置的情况。在 FerryVNC 保持「直连」，VNC 主机填 `127.0.0.1`，端口填 `15900`。把命令里的 `user@server` 换成你的 SSH 用户名和服务器地址。保持此终端运行，使用结束后按 Ctrl+C 关闭隧道。

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:15900:127.0.0.1:5900 user@server
```

[SSH 本地端口转发](https://man.openbsd.org/ssh.1#L)将本机的 `15900` 转到远端的 `5900`。两条 VNC 连接可共用这个隧道，无需向公网开放 VNC 端口。

### 3. 在 FerryVNC 中连接

1. 按第 2 步所选方式填写主机和端口。VNC 用户名留空，密码填第 1 步设置的 VNC 密码。
2. 本例由 SSH 隧道加密，保持默认的[自动协商](GUIDE.md#tls-与证书)即可。将鼠标移到画面顶部中央唤出工具栏，点击 ⓘ 可查看加密状态，显示的「未加密」指 VNC 本身。此配置使用 RFB 3.6，不支持「高级选项」中的「仅允许受信任的 TLS 连接」。
3. 保持默认设置即可连接并使用文件传输。如需独立下载，展开「高级选项」并勾选「独立下载连接」，然后点击「连接」。
4. 打开工具栏的「文件」，进入远端账号可读的目录，下载一个文件。首次浏览和首次独立下载时，客户端会分别向服务器确认文件权限。

## 验证与排错

开启独立下载后，在「连接信息 → 连接诊断 → 性能详情」查看「桌面连接」和「独立下载」。下载大文件时，观察两条连接各自的下行速率。独立连接失败时会显示回退提示，需重新发起中断的任务。

在远端另开终端，运行 [`ss -tn state established 'sport = :5900'`](https://man7.org/linux/man-pages/man8/ss.8.html)。若只有这一台 FerryVNC 客户端，普通模式应有一条已建立的连接，独立下载模式在登录后就应有两条。自定义端口时替换 `5900`。

| 现象 | 检查方法 |
| --- | --- |
| x11vnc 无法打开显示 | 在目标 X11 桌面的终端运行 `echo "$DISPLAY"`，确认显示号和启动用户。由服务管理器启动时还要检查 `-auth` 路径。 |
| 能看桌面，但「文件」不可用 | 检查 x11vnc 是否启用了 `-ultrafilexfer`，并确认收藏已开启文件传输且未勾选只读查看。若确认是使用标准 RFB 3.3、3.7 或 3.8 的 x11vnc，请开启「x11vnc 文件传输兼容」并重新连接。其他服务端的协商条件见[文件传输](GUIDE.md#文件传输)。 |
| 打开「文件」后被拒绝 | 可收起面板继续操作桌面。若服务端遇到未知文件请求时主动断开连接，重新输入密码并选择「仅连接桌面」。 |
| 独立下载连接失败或桌面断开 | 若桌面仍在线，后续下载自动走主连接。桌面断开时请先关闭该选项再重连。确认 `-shared` 生效，两次登录指向同一桌面，代理也允许并发连接。 |
| 服务刚启动时，独立下载模式下输入回显延迟 | 先用默认单连接对照。局域网可在隔离环境试用 [`-speeds lan`](https://manpages.debian.org/trixie/x11vnc/x11vnc.1.en.html#speeds) 指定调度参数。参见 [4K 回显实测](TESTING.md#4k-连续传输与回显)，实际效果随网络和负载变化。 |
| 桌面正常，文件功能暂停 | 主连接上的文件传输中止后可能需要重连。若仅独立下载中止，可在原桌面重新发起下载。 |
| 能列出目录，但无法下载或上传 | 检查服务端账号对目标文件的读取权限和对上传目录的写入权限。 |
| 下载时画面仍滞后 | 两条连接仍可能争用同一条 SSH 隧道的带宽。可参考[独立下载实测](TESTING.md#独立下载对照)。 |

### 剪贴板排错

- **首次收不到文本**　x11vnc 0.9.17 [默认等待 15 秒](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/selection.c#L51)才开始转发选区。在 RFB 3.6 模式下，进入桌面后可直接点一次「接收文本」并等待。可在远端 X11 终端运行 `printf 'FerryVNC test' | xclip -selection clipboard -target STRING` 验证。该版本[请求的是 XA_STRING](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/xevents.c#L1451-L1526)，只提供 UTF8_STRING 的应用可能无法传回文本。
- **收到的是此前选中的内容**　默认配置会轮询 PRIMARY 和 CLIPBOARD，客户端无法区分两者。只需同步明确复制的文本时，在服务端加 `-noprimary`。
- **只改末尾后仍收到旧文本**　该版本[先比较长度和前 32 字节](https://github.com/LibVNC/x11vnc/blob/0.9.17/src/selection.c#L468-L477)，两项均相同可能漏发。可先复制开头不同的短文本，等客户端收到后再复制目标文本。若服务端允许控制命令，也可等一轮轮询后，在同一 X11 桌面执行 `x11vnc -R resend_clipboard`。这会把服务端缓存重发给已连接的客户端，共享桌面时请留意内容。
