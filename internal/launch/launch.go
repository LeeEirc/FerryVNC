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
)

const Usage = `用法：
  FerryVNC
  FerryVNC 主机[:端口] [--username 用户名] [--password 密码] [--accept-tlsvnc]
  FerryVNC --host 主机 [--port 端口] [--username 用户名] [--password 密码] [--accept-tlsvnc]
  FerryVNC --device 设备名称或ID [--password 密码] [--accept-tlsvnc]
  FerryVNC ferryvnc://[用户名@]主机[:端口]

不带参数时打开设备中心。默认端口为 5900，IPv6 地址带端口时请加方括号。
命令行直连或连接已保存设备时，可用环境变量 FERRYVNC_PASSWORD 传入本次密码。
--password 优先，但可能留在命令历史和进程列表中。链接不接受密码，也不读取环境密码。
--accept-tlsvnc 仅在本次连接协商到 TLSVNC 时，提前确认无法验证服务器身份的风险。
仍需 VNC 密码，不强制使用 TLS。仅在可信网络或已验证的加密隧道中使用。链接不接受此选项。
`

type Request struct {
	Profile      app.Profile
	Device       string
	Password     string
	HasPassword  bool // An explicitly empty password also overrides stored credentials.
	AcceptTLSVNC bool
}

var (
	errArguments = errors.New("启动参数无效，请使用 --help 查看用法")
	errAddress   = errors.New("请提供有效的主机名或 IP 地址，端口只能指定一次")
	errURL       = errors.New("连接链接无效，请使用 ferryvnc://[用户名@]主机[:端口]，不要在链接中包含密码")
)

// Parse takes arguments without the executable name. A URL must stand alone:
// opening an external link must never forward credentials from this process.
func Parse(args []string, lookupEnv func(string) (string, bool)) (Request, error) {
	if len(args) == 0 {
		return Request{}, nil
	}
	if len(args) == 1 && strings.Contains(args[0], "://") && !strings.HasPrefix(args[0], "-") {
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
		case "--host", "--port", "--username", "--device", "--password":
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

	r.Device = values["--device"]
	if r.Device != "" {
		if values["--host"] != "" || values["--port"] != "" || values["--username"] != "" {
			return Request{}, errors.New("--device 不能与主机、端口或用户名同时使用")
		}
	} else {
		var err error
		r.Profile, err = direct(values["--host"], values["--port"], values["--username"])
		if err != nil {
			return Request{}, err
		}
	}
	r.Password, r.HasPassword = values["--password"]
	if !r.HasPassword && lookupEnv != nil {
		r.Password, r.HasPassword = lookupEnv("FERRYVNC_PASSWORD")
	}
	return r, nil
}

// ParseURL accepts only a temporary endpoint and an optional username. Never
// allow a link to select a stored device, a gateway, or a credential source.
func ParseURL(raw string) (Request, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ferryvnc" || u.Host == "" || strings.Contains(raw, "#") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		(strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[")) {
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
	if len(query) > 0 {
		if user != "" || len(query) != 1 || len(query["username"]) != 1 || query.Get("username") == "" {
			return Request{}, errURL
		}
		user = query.Get("username")
	}
	p, err := direct(u.Host, "", user)
	if err != nil {
		return Request{}, errURL
	}
	return Request{Profile: p}, nil
}

func direct(endpoint, port, user string) (app.Profile, error) {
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
		port = "5900"
	}
	p := app.Profile{Host: host, Port: port, User: user, Files: true}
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
	}
	if r.HasPassword {
		p.RememberPassword, p.PasswordPending = false, false
	}
	return p, p.Validate()
}
