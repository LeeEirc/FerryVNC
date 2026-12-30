// Package app holds the application policies shared by FerryVNC interfaces.
package app

import (
	"errors"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

// Password deliberately has no place in the persisted schema.
type Profile struct {
	ID                string `json:",omitempty"`
	Starred           bool   `json:",omitempty"`
	LastConnected     int64  `json:",omitempty"` // Unix seconds, zero before the first successful session.
	Name              string `json:",omitempty"`
	Host, Port, User  string
	Transport         string         `json:",omitempty"`
	WebPath           string         `json:",omitempty"`
	WebQuery          string         `json:"-"` // CLI-only. Never persist gateway queries.
	Auth              rfb.AuthMode   `json:",omitempty"`
	Identity          ServerIdentity `json:",omitzero"`
	CAPEM             string         `json:",omitempty"`
	RememberPassword  bool           `json:",omitempty"`
	PasswordPending   bool           `json:",omitempty"` // Opted in, awaiting a successful credential write.
	TLS, Files        bool
	ViewOnly          bool                `json:",omitempty"`
	AutoReconnect     bool                `json:",omitempty"`
	X11VNCFiles       bool                `json:",omitempty"`
	SeparateDownloads bool                `json:",omitempty"`
	Proxy             proxy.Config        `json:",omitzero"`
	Display           display.Preferences `json:",omitzero"`
}

func (p Profile) webEndpoint() webvnc.Endpoint {
	return webvnc.Endpoint{Transport: p.Transport, Path: p.WebPath, Query: p.WebQuery}
}

func (p Profile) Address() (string, error) {
	if p.Transport == webvnc.KasmVNC {
		if p.Auth != rfb.AuthAuto || p.TLS {
			return "", errors.New("KasmVNC 使用 WSS 和 HTTPS Basic 登录，请勿指定内层 VNC 认证")
		}
		if strings.Contains(p.User, ":") {
			return "", errors.New("KasmVNC 用户名不能包含冒号")
		}
	}
	if err := p.webEndpoint().Validate(); err != nil {
		return "", err
	}
	if p.Transport != "" && strings.ContainsAny(p.Host, "?#\\") {
		return "", errors.New("WebSocket 主机不能含有路径或查询参数")
	}
	return proxy.Address(p.Host, p.Port)
}

// DisplayName also works for favorites saved before names were supported.
func (p Profile) DisplayName() string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return p.DisplayAddress()
}

// DisplayAddress keeps even an invalid saved endpoint visible for editing.
func (p Profile) DisplayAddress() string {
	address, err := p.Address()
	if err != nil {
		return p.Host + " · " + p.Port
	}
	if p.Transport != "" {
		endpoint := p.webEndpoint()
		endpoint.Query = ""
		return endpoint.URL(address)
	}
	return address
}

// Validate checks a favorite without asking for either password.
func (p Profile) Validate() error {
	if err := p.Display.Validate(); err != nil {
		return err
	}
	if _, err := p.Address(); err != nil {
		return err
	}
	if err := p.Auth.Validate(p.TLS, p.User); err != nil {
		return err
	}
	if _, err := p.customCA(); err != nil {
		return err
	}
	_, err := p.Proxy.Gateway()
	return err
}

// SupportsX11VNCFiles reports whether the selected login can negotiate
// TLSVNC or X509VNC. The session checks the actual handshake separately.
func SupportsX11VNCFiles(auth rfb.AuthMode) bool {
	return auth.SupportsTLS() || auth == rfb.AuthTLSVNC
}

// Normalized also handles favorites saved before file options were dependent.
func (p Profile) Normalized() Profile {
	p.Name = strings.TrimSpace(p.Name)
	if p.Transport != "" {
		p.WebPath = p.webEndpoint().EscapedPath()
	}
	p.Files = p.Files && !p.ViewOnly && p.Transport != webvnc.KasmVNC
	p.X11VNCFiles = p.X11VNCFiles && p.Files && SupportsX11VNCFiles(p.Auth)
	p.SeparateDownloads = p.SeparateDownloads && p.Files
	return p
}

// Device metadata and password storage preferences do not distinguish two
// otherwise identical saved connections.
func (p Profile) favoriteKey() Profile {
	p.ID, p.Starred, p.LastConnected = "", false, 0
	p.Identity = ServerIdentity{}
	p.RememberPassword, p.PasswordPending = false, false
	return p.Normalized()
}

// ReviewKey matches pending file operations across manual and automatic retries.
func (p Profile) ReviewKey() Profile {
	p.Name = ""
	p.AutoReconnect = false
	p.Display = display.Preferences{}
	return p.favoriteKey()
}

// Connection validates the settings and builds session-only options.
func (p Profile) Connection(password, proxyPassword string) (string, session.Options, error) {
	if err := p.Display.Validate(); err != nil {
		return "", session.Options{}, err
	}
	address, err := p.Address()
	if err != nil {
		return "", session.Options{}, err
	}
	if err := p.Auth.Validate(p.TLS, p.User); err != nil {
		return "", session.Options{}, err
	}
	tlsConfig, err := p.tlsConfig()
	if err != nil {
		return "", session.Options{}, err
	}
	dial, err := p.Proxy.Dialer(proxyPassword)
	if err != nil {
		return "", session.Options{}, err
	}
	p = p.Normalized()
	return address, session.Options{
		Web: p.webEndpoint(), Dial: dial, User: p.User, Password: password, Auth: p.Auth, RequireTLS: p.TLS, TLS: tlsConfig,
		ViewOnly: p.ViewOnly, Display: p.Display,
		Files: p.Files, X11VNCFiles: p.X11VNCFiles, SeparateDownloads: p.SeparateDownloads,
	}, nil
}
