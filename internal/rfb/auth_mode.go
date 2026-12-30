package rfb

import (
	"errors"
	"strings"
)

// AuthMode restricts the authentication methods accepted from the server.
type AuthMode string

const (
	AuthAuto     AuthMode = ""
	AuthVNC      AuthMode = "vnc"
	AuthApple    AuthMode = "apple"
	AuthRA2      AuthMode = "ra2"
	AuthRA2_256  AuthMode = "ra2_256"
	AuthRA2ne    AuthMode = "ra2ne"
	AuthRA2ne256 AuthMode = "ra2ne_256"
	AuthVeNCrypt AuthMode = "vencrypt"
	AuthTight    AuthMode = "tight"
	AuthMSLogon  AuthMode = "mslogon"
	AuthTLSNone  AuthMode = "tlsnone"
	AuthTLSVNC   AuthMode = "tlsvnc"
	AuthTLSPlain AuthMode = "tlsplain"
)

// SupportsTLS reports whether this mode can negotiate an X.509 TLS stream.
func (a AuthMode) SupportsTLS() bool {
	return a == AuthAuto || a == AuthVNC || a == AuthVeNCrypt
}

func (a AuthMode) Validate(requireTLS bool, user string) error {
	return a.validate(requireTLS, strings.TrimSpace(user) != "")
}

func (cfg *Config) canPromptUsername() bool {
	return cfg.PromptUsername != nil && cfg.Match == nil && !cfg.NoFramebuffer
}

func (cfg *Config) validateAuth() error {
	return cfg.Auth.validate(cfg.tlsOnly(), strings.TrimSpace(cfg.User) != "" || cfg.canPromptUsername())
}

func (a AuthMode) validate(requireTLS, hasUser bool) error {
	if a.SupportsTLS() {
		return nil
	}
	switch a {
	case AuthApple:
		if !hasUser {
			return errors.New("Apple 屏幕共享认证需要用户名")
		}
	case AuthMSLogon, AuthTLSPlain:
		if !hasUser {
			return errors.New("此认证方式需要用户名")
		}
	case AuthRA2, AuthRA2_256, AuthRA2ne, AuthRA2ne256, AuthTight, AuthTLSNone, AuthTLSVNC:
	default:
		return errors.New("未知的认证方式，请重新选择")
	}
	if requireTLS {
		return errors.New("严格 TLS 模式仅支持自动、VNC 密码或 VeNCrypt 认证")
	}
	return nil
}

// Check both the outer RFB security list and the VeNCrypt subtype list.
// Type 17 is handled separately as it only requests another list.
func (a AuthMode) allows(method uint32) bool {
	switch a {
	case AuthAuto:
		return true
	case AuthVNC:
		return method == secVNC || method == secTight || method == secVeNCrypt || method == subX509VNC || method == subTLSVNC
	case AuthTight:
		return method == secTight
	case AuthMSLogon:
		return isMSLogon(method)
	case AuthTLSNone:
		return method == secVeNCrypt || method == subTLSNone
	case AuthTLSVNC:
		return method == secVeNCrypt || method == subTLSVNC
	case AuthTLSPlain:
		return method == secVeNCrypt || method == subTLSPlain
	case AuthApple:
		return method == secApple
	case AuthRA2:
		return method == secRA2
	case AuthRA2_256:
		return method == secRA2_256
	case AuthRA2ne:
		return method == secRA2ne
	case AuthRA2ne256:
		return method == secRA2ne256
	case AuthVeNCrypt:
		return method == secVeNCrypt || method == subX509None || method == subX509VNC || method == subX509Plain
	}
	return false
}

// UsesPassword reports whether this session authenticated with a password.
func (n Negotiation) UsesPassword() bool {
	switch n.SecurityType {
	case secVNC, secApple, secAppleSRP, secRA2, secRA2_256, secRA2ne, secRA2ne256, subX509VNC, subX509Plain, subTLSVNC, subTLSPlain:
		return true
	default:
		return isMSLogon(n.SecurityType)
	}
}
