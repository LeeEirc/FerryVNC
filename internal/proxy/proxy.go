// Package proxy connects a VNC client through an optional gateway.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"golang.org/x/net/proxy"
)

const (
	SOCKS5 = "socks5"
	SSH    = "ssh"
)

// Config is safe to store in favorites. The zero value means direct TCP.
type Config struct {
	Kind, Host, Port, User string
	KeyFile                string `json:",omitempty"`
}

func Address(host, port string) (string, error) {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || strings.ContainsAny(host, " /\t\r\n[]@\x00") {
		return "", errors.New("请输入主机名或 IP 地址")
	}
	if strings.Contains(host, ":") && net.ParseIP(strings.SplitN(host, "%", 2)[0]) == nil {
		return "", errors.New("请在端口栏单独填写端口")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", errors.New("端口应在 1 到 65535 之间")
	}
	return net.JoinHostPort(host, strconv.Itoa(int(n))), nil
}

func (c Config) Gateway() (string, error) {
	switch c.Kind {
	case "":
		if c == (Config{}) {
			return "", nil
		}
		return "", errors.New("请选择代理类型")
	case SSH:
		if strings.TrimSpace(c.User) == "" {
			return "", errors.New("请输入 SSH 用户名")
		}
	case SOCKS5:
		if len(c.User) > 255 {
			return "", errors.New("SOCKS5 用户名不能超过 255 字节")
		}
	default:
		return "", errors.New("不支持此代理类型，请重新选择")
	}
	addr, err := Address(c.Host, c.Port)
	if err != nil {
		return "", fmt.Errorf("代理设置：%w", err)
	}
	return addr, nil
}

// Dialer returns nil only for direct TCP. Leave name resolution to the gateway
// and keep the VNC hostname for certificate verification in the RFB handshake.
func (c Config) Dialer(password string) (func(context.Context, string, string) (net.Conn, error), error) {
	gateway, err := c.Gateway()
	if err != nil || gateway == "" {
		return nil, err
	}
	if c.Kind == SSH {
		return func(ctx context.Context, _, target string) (net.Conn, error) {
			return c.dialSSH(ctx, gateway, target, password)
		}, nil
	}
	var auth *proxy.Auth
	if c.User != "" || password != "" {
		if c.User == "" || password == "" {
			return nil, errors.New("SOCKS5 用户名和密码需同时填写，或同时留空")
		}
		if len(password) > 255 {
			return nil, errors.New("SOCKS5 密码不能超过 255 字节")
		}
		auth = &proxy.Auth{User: c.User, Password: password}
	}
	d, err := proxy.SOCKS5("tcp", gateway, auth, &net.Dialer{})
	if err != nil {
		return nil, err
	}
	dialer, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, errors.New("SOCKS5 不支持可取消的连接")
	}
	return dialer.DialContext, nil
}
