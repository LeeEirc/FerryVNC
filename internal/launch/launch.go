// Package launch turns command-line arguments and ferryvnc links into connection
// requests. Passwords and TLSVNC consent belong to one launch only.
package launch

import (
	"errors"
	"flag"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

const Usage = `用法：
  FerryVNC
  FerryVNC 主机[:端口] [--username 用户名] [--password 密码] [--ca-file 文件 | --accept-tlsvnc]
  FerryVNC 主机[:端口] --x11vnc-files [--ca-file 文件 | --accept-tlsvnc]
  FerryVNC 主机[:端口] --apple-high-performance [--apple-displays 1|2] [--username 用户名]
  FerryVNC --host 主机 [--port 端口] [--username 用户名] [--password 密码] [--ca-file 文件 | --accept-tlsvnc]
  FerryVNC wss://主机[:端口]/websockify [--username 用户名] [--password 密码] [--ca-file 文件]
  FerryVNC --protocol kasmvnc https://主机[:端口] [--username 用户名] [--password 密码] [--ca-file 文件]
  FerryVNC kasmvnc://主机[:端口]/websockify [--username 用户名] [--password 密码] [--ca-file 文件]
  FerryVNC --device 设备名称或ID [--password 密码] [--accept-tlsvnc] [--x11vnc-files] [--apple-high-performance] [--apple-displays 1|2]
  FerryVNC ferryvnc://[用户名@]主机[:端口]
  FerryVNC ferryvnc://[用户名@]主机[:端口]/websockify?transport=wss
  FerryVNC ferryvnc://[用户名@]主机[:端口]?transport=kasmvnc
  FerryVNC "ferryvnc://主机?quality=smooth&max-fps=30&encoding=tight"

不带参数时打开设备中心。默认端口为 5900，IPv6 地址带端口时请加方括号。
WebSocket 使用网关实际路径，ws 默认端口 80，wss 默认端口 443。请优先使用 wss。
标准 WebSocket 地址可带临时网关查询参数。ferryvnc 链接只接受 transport、username、quality、max-fps 和 encoding。
直连和 --device 均支持 --quality auto|hd|smooth|saver、--max-fps 1..60|auto、--encoding auto|tight|zrle|raw|h264。
H.264 需要本机 FFmpeg 动态库和服务端支持，条件不满足时保留常规 VNC 编码。
仅本次覆盖指定的画面选项。帧率为 auto 时跟随画面模式，服务器可能使用其他编码。
KasmVNC 仅使用 WSS，默认端口 443，默认路径 /websockify。可在 --protocol kasmvnc 后使用 https 或 wss 地址。
--ca-file 为本次直连添加一张 PEM 或 DER 格式 CA 证书。普通 VNC 直连会启用严格 TLS，
只接受 VeNCrypt X.509。WSS 和 KasmVNC 则用于校验网关证书。
命令行直连或连接已保存设备时，可用环境变量 FERRYVNC_PASSWORD 传入本次密码。
--password 优先，但可能留在命令历史和进程列表中。链接不接受密码，也不读取环境密码。
--accept-tlsvnc 仅在本次连接协商到 TLSVNC 时，提前确认无法验证服务器身份的风险。
仍需 VNC 密码，不强制使用 TLS。仅在可信网络或已验证的加密隧道中使用。链接不接受此选项。
--x11vnc-files 为本次连接启用 x11vnc 文件传输兼容，仅用于已开启 -ultrafilexfer 的 x11vnc。
登录后首次使用文件传输时查询权限。此选项不改变认证方式、加密或证书校验，链接不接受此选项。
--apple-high-performance 在本次直连 Mac 时尝试高性能屏幕共享（HEVC），远端显示器可能变黑。
本机音频不可用时仍可查看画面。高性能模式不可用时按原有设置自动回退到标准 VNC。链接不接受此选项。
--apple-displays 1|2 指定本次请求的虚拟显示器数量，默认 1 台。需同时指定 --apple-high-performance，
或使用已开启高性能屏幕共享的设备。链接不接受此选项。
`

type Request struct {
	Profile              app.Profile
	Device               string
	Password             string
	HasPassword          bool // An explicitly empty password also overrides stored credentials.
	AcceptTLSVNC         bool
	overrides            displayOptions
	x11VNCFiles          bool // Apply to a copy of the saved device after lookup.
	appleHighPerformance bool
	appleDisplays        int
}

func (r Request) applyApple(p *app.Profile) error {
	if r.appleHighPerformance {
		p.AppleHighPerformance = true
	}
	if r.appleDisplays != 0 {
		if !p.AppleHighPerformance {
			return errors.New("--apple-displays 需要 --apple-high-performance 或已开启高性能屏幕共享的设备")
		}
		p.AppleDisplays = r.appleDisplays
	}
	return nil
}

// Keep an omitted option distinct from an explicit reset to auto until
// --device has been resolved. Overrides only affect a copy of the device.
type displayOptions struct {
	quality, fps, encoding string
}

func (o displayOptions) apply(p *display.Preferences) error {
	if o.quality != "" {
		p.Quality = display.Mode(o.quality)
		if o.quality == "auto" {
			p.Quality = display.Auto
		}
	}
	if o.fps != "" {
		p.MaxFPS = display.ParseFPS(o.fps)
		if o.fps == "auto" {
			p.MaxFPS = 0
		}
	}
	if o.encoding != "" {
		p.Encoding = o.encoding
		if o.encoding == "auto" {
			p.Encoding = ""
		}
	}
	return p.Validate()
}

var (
	errArguments = errors.New("启动参数无效，请使用 --help 查看用法")
	errAddress   = errors.New("请提供有效的主机名或 IP 地址，端口只能指定一次")
	errURL       = errors.New("连接链接无效，请检查 ferryvnc 地址和传输方式，不要在链接中包含密码")
	errKasmURL   = errors.New("KasmVNC 请使用 kasmvnc:// 地址，或指定 --protocol kasmvnc 和 https 或 wss 地址，不能带查询参数")
	errKasmTLS   = errors.New("KasmVNC 不支持 --accept-tlsvnc")
	errX11Files  = errors.New("--x11vnc-files 需要启用文件传输，不能用于只读或 KasmVNC 连接")
)

// Parse takes arguments without the executable name. Only ferryvnc links
// are registered with the OS. They cannot inherit CLI options or credentials.
func Parse(args []string, lookupEnv func(string) (string, bool)) (Request, error) {
	if len(args) == 0 {
		return Request{}, nil
	}
	if scheme, _, ok := strings.Cut(args[0], "://"); len(args) == 1 && ok && strings.EqualFold(scheme, "ferryvnc") {
		return ParseURL(args[0])
	}

	// Accept options on either side of the positional address. Do not echo
	// invalid arguments or parser errors, which can contain a password.
	values := make(map[string]string)
	var r Request
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "-h", "--help":
			return Request{}, flag.ErrHelp
		case "--accept-tlsvnc":
			if inline || r.AcceptTLSVNC {
				return Request{}, errArguments
			}
			r.AcceptTLSVNC = true
			continue
		case "--x11vnc-files":
			if inline || r.x11VNCFiles {
				return Request{}, errArguments
			}
			r.x11VNCFiles = true
			continue
		case "--apple-high-performance":
			if inline || r.appleHighPerformance {
				return Request{}, errArguments
			}
			r.appleHighPerformance = true
			continue
		case "--host", "--port", "--username", "--device", "--password", "--protocol", "--ca-file",
			"--quality", "--max-fps", "--encoding", "--apple-displays":
			if !inline {
				if len(args) == 0 || strings.HasPrefix(args[0], "--") {
					return Request{}, errArguments
				}
				value, args = args[0], args[1:]
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return Request{}, errArguments
			}
			key, value = "--host", arg
		}
		if _, seen := values[key]; seen || (key != "--password" && strings.TrimSpace(value) == "") {
			return Request{}, errArguments
		}
		values[key] = value
	}

	if v := values["--apple-displays"]; v != "" {
		switch v {
		case "1":
			r.appleDisplays = 1
		case "2":
			r.appleDisplays = 2
		default:
			return Request{}, errors.New("--apple-displays 只能为 1 或 2")
		}
	}
	r.Device = values["--device"]
	if r.Device != "" {
		if values["--host"] != "" || values["--port"] != "" || values["--username"] != "" || values["--protocol"] != "" {
			return Request{}, errors.New("--device 不能与主机、端口、用户名或协议同时使用")
		}
	} else {
		var err error
		r.Profile, err = commandEndpoint(values["--host"], values["--port"], values["--username"], values["--protocol"])
		if err != nil {
			return Request{}, err
		}
		if r.AcceptTLSVNC && r.Profile.Transport == webvnc.KasmVNC {
			return Request{}, errKasmTLS
		}
		if err := r.applyApple(&r.Profile); err != nil {
			return Request{}, err
		}
		if r.x11VNCFiles {
			if !r.Profile.Files {
				return Request{}, errX11Files
			}
			r.Profile.X11VNCFiles = true
		}
	}
	options := displayOptions{values["--quality"], values["--max-fps"], values["--encoding"]}
	if err := options.apply(&r.Profile.Display); err != nil {
		return Request{}, err
	}
	if r.Device != "" {
		r.overrides = options
		r.Profile = app.Profile{}
	}
	if path := values["--ca-file"]; path != "" {
		if r.Device != "" || r.Profile.Transport == "ws" {
			return Request{}, errors.New("--ca-file 仅支持命令行直连 VNC、WSS 或 KasmVNC")
		}
		if r.Profile.Transport == "" {
			if r.AcceptTLSVNC {
				return Request{}, errors.New("VNC 直连时 --ca-file 需要验证服务器证书，不能与 --accept-tlsvnc 同用")
			}
			// The CA authenticates the RFB server itself. Never fall back
			// to VncAuth or anonymous TLS when it was explicitly requested.
			r.Profile.TLS = true
		}
		cert, err := app.ImportCA(path)
		if err != nil {
			return Request{}, err
		}
		r.Profile.CAPEM = cert
	}
	r.Password, r.HasPassword = values["--password"]
	if !r.HasPassword && lookupEnv != nil {
		r.Password, r.HasPassword = lookupEnv("FERRYVNC_PASSWORD")
	}
	return r, nil
}

func parseEndpointURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || strings.Contains(raw, "#") ||
		(strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[")) {
		return nil, errAddress
	}
	return u, nil
}

// A WebSocket CLI address is a gateway endpoint. Preserve escaped paths and
// signed queries verbatim. Credentials for the VNC desktop use CLI options.
func commandEndpoint(host, port, user, protocol string) (app.Profile, error) {
	p := app.Profile{Host: host, Port: port, User: user}
	if protocol != "" && protocol != webvnc.KasmVNC {
		return app.Profile{}, errArguments
	}
	if protocol == "" && !strings.Contains(host, "://") {
		return direct(p)
	}
	u, err := parseEndpointURL(host)
	if err != nil || port != "" || u.User != nil {
		return app.Profile{}, errAddress
	}
	p.Host, p.Transport, p.WebPath = u.Host, u.Scheme, u.EscapedPath()
	// KasmVNC sends credentials during the HTTP upgrade. Never infer it
	// from a port, a gateway path or a generic HTTPS/WSS address.
	if protocol == webvnc.KasmVNC || u.Scheme == webvnc.KasmVNC {
		if (u.Scheme != "https" && u.Scheme != "wss" && u.Scheme != webvnc.KasmVNC) || u.RawQuery != "" || u.ForceQuery {
			return app.Profile{}, errKasmURL
		}
		p.Transport = webvnc.KasmVNC
		return direct(p)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return app.Profile{}, errAddress
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return app.Profile{}, errAddress
	}
	for name := range query {
		if strings.EqualFold(name, "password") {
			return app.Profile{}, errAddress
		}
	}
	p.WebQuery = u.RawQuery
	return direct(p)
}

// ParseURL accepts only a temporary endpoint, username and display options. Never
// forward the link's query to the server or select a stored credential source.
func ParseURL(raw string) (Request, error) {
	u, err := parseEndpointURL(raw)
	if err != nil || u.Scheme != "ferryvnc" {
		return Request{}, errURL
	}
	user := u.User.Username()
	if _, password := u.User.Password(); password || (u.User != nil && user == "") {
		return Request{}, errURL
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Request{}, errURL
	}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return Request{}, errURL
		}
		switch key {
		case "username":
			if user != "" {
				return Request{}, errURL
			}
			user = values[0]
		case "transport":
			if values[0] != "ws" && values[0] != "wss" && values[0] != webvnc.KasmVNC {
				return Request{}, errURL
			}
		case "quality", "max-fps", "encoding":
		default:
			return Request{}, errURL
		}
	}
	p := app.Profile{Host: u.Host, User: user, Transport: query.Get("transport")}
	options := displayOptions{query.Get("quality"), query.Get("max-fps"), query.Get("encoding")}
	if err := options.apply(&p.Display); err != nil {
		return Request{}, errURL
	}
	if p.Transport != "" {
		p.WebPath = u.EscapedPath()
	} else if u.EscapedPath() != "" && u.EscapedPath() != "/" {
		return Request{}, errURL
	}
	p, err = direct(p)
	if err != nil {
		return Request{}, errURL
	}
	return Request{Profile: p}, nil
}

func direct(p app.Profile) (app.Profile, error) {
	endpoint, port, user := p.Host, p.Port, p.User
	host := endpoint
	bracketed := strings.HasPrefix(endpoint, "[")
	if bracketed && strings.HasSuffix(endpoint, "]") {
		host = endpoint[1 : len(endpoint)-1]
	} else if bracketed || strings.Count(endpoint, ":") == 1 {
		var err error
		if port != "" {
			return app.Profile{}, errAddress
		}
		host, port, err = net.SplitHostPort(endpoint)
		if err != nil || port == "" {
			return app.Profile{}, errAddress
		}
	}
	if bracketed || strings.ContainsAny(host, ":%") {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() {
			return app.Profile{}, errAddress
		}
	}
	if strings.ContainsAny(host, "?#\\") || strings.HasPrefix(host, "-") ||
		strings.IndexFunc(host, unicode.IsSpace) >= 0 || strings.IndexFunc(host, unicode.IsControl) >= 0 ||
		strings.IndexFunc(user, unicode.IsControl) >= 0 || !utf8.ValidString(host) || !utf8.ValidString(user) {
		return app.Profile{}, errAddress
	}
	if port == "" {
		port = webvnc.DefaultPort(p.Transport)
	}
	p.Host, p.Port, p.Files = host, port, true
	p = p.Normalized()
	return p, p.Validate()
}

// Resolve prefers a stable device ID to a display name. Never pick a device
// based on list order or reuse a saved profile for an ad hoc endpoint.
func (r Request) Resolve(profiles []app.Profile) (app.Profile, error) {
	p := r.Profile
	if r.Device != "" {
		matches := 0
		for _, saved := range profiles {
			if saved.ID == r.Device {
				p, matches = saved, 1
				break
			}
			if saved.Name == r.Device {
				p = saved
				matches++
			}
		}
		switch {
		case matches == 0:
			return app.Profile{}, errors.New("找不到指定的设备，请核对设备名称或 ID")
		case matches > 1:
			return app.Profile{}, errors.New("存在多个同名设备，请使用设备 ID")
		}
		if err := r.overrides.apply(&p.Display); err != nil {
			return app.Profile{}, err
		}
		if err := r.applyApple(&p); err != nil {
			return app.Profile{}, err
		}
		if r.x11VNCFiles {
			if !p.Normalized().Files {
				return app.Profile{}, errX11Files
			}
			p.X11VNCFiles = true
		}
	}
	if r.HasPassword {
		p.RememberPassword, p.PasswordPending = false, false
	}
	if r.AcceptTLSVNC && p.Transport == webvnc.KasmVNC {
		return app.Profile{}, errKasmTLS
	}
	return p, p.Validate()
}
