package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

// PasswordStore is the platform's protected credential store.
type PasswordStore interface {
	Get(account string) (string, bool, error)
	Set(account, value string) error
	Delete(account string) error
}

// SameLogin ignores display and session preferences unrelated to credentials.
func (p Profile) SameLogin(other Profile) bool {
	account := passwordAccount(p)
	return account != "" && account == passwordAccount(other)
}

// The system may display account names. Keep endpoints and usernames out of
// them, and let favorites share a password only for the same login and route.
func passwordAccount(p Profile) string {
	address, err := p.Address()
	if err != nil {
		return ""
	}
	gateway, err := p.Proxy.Gateway()
	if err != nil {
		return ""
	}
	canonical := func(addr string) string {
		if ip, err := netip.ParseAddrPort(addr); err == nil {
			return ip.String() // preserve the case of an IPv6 zone
		}
		return strings.ToLower(addr)
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%q %q %q %t", canonical(address), p.User, string(p.Auth), p.TLS)
	fmt.Fprintf(sum, " %q %q %q %q", p.Proxy.Kind, canonical(gateway), p.Proxy.User, p.Proxy.KeyFile)
	if p.Transport != "" {
		fmt.Fprintf(sum, " web %q %q %q", p.Transport, p.webEndpoint().EscapedPath(), p.WebQuery)
	}
	if p.CAPEM != "" {
		fmt.Fprintf(sum, " %q", p.CAPEM)
	}
	return fmt.Sprintf("vnc-v1-%x", sum.Sum(nil))
}

// An automatic connection may negotiate a different login on a later visit.
// Keep the actual method alongside the password in the same system item.
type savedPassword struct {
	SecurityType uint32
	RA2Subtype   byte
	VeNCrypt     bool
	Tight        bool
	Password     string
}

// A device can opt in before its first password login. Existing devices
// written before PasswordPending was added retain their saved credentials.
func (p Profile) CanUseSavedPassword() bool {
	return p.RememberPassword && !p.PasswordPending
}

// LoadPassword is called only after the server has selected a login method.
func (p Profile) LoadPassword(store PasswordStore, n rfb.Negotiation) (string, error) {
	if !p.CanUseSavedPassword() || !n.UsesPassword() {
		return "", nil
	}
	account := passwordAccount(p)
	if account == "" {
		return "", errors.New("无法确定密码对应的连接，请检查连接设置")
	}
	value, ok, err := store.Get(account)
	if err != nil {
		return "", errors.New("无法从系统读取 VNC 密码，请手动输入")
	}
	var saved savedPassword
	if !ok || json.Unmarshal([]byte(value), &saved) != nil || saved.Password == "" {
		return "", errors.New("未找到已保存的 VNC 密码，请手动输入")
	}
	if saved.SecurityType != n.SecurityType || saved.RA2Subtype != n.RA2Subtype || saved.VeNCrypt != n.VeNCrypt || saved.Tight != n.Tight {
		return "", errors.New("VNC 认证方式已变化，请重新手动输入密码")
	}
	return saved.Password, nil
}

// Call only after login succeeds. A server accepting unauthenticated access
// has not verified the password entered in the form.
func (p *Profile) SavePassword(store PasswordStore, password string, n rfb.Negotiation) error {
	if !p.RememberPassword || password == "" || !n.UsesPassword() {
		return nil
	}
	value, err := json.Marshal(savedPassword{
		SecurityType: n.SecurityType, RA2Subtype: n.RA2Subtype, VeNCrypt: n.VeNCrypt, Tight: n.Tight, Password: password,
	})
	account := passwordAccount(*p)
	if err != nil || account == "" || store.Set(account, string(value)) != nil {
		p.PasswordPending = true
		return errors.New("系统未能保存 VNC 密码，下次连接请手动输入")
	}
	p.PasswordPending = false
	return nil
}

// ForgetPassword removes the credential when the last opt-in is removed.
func (previous Profile) ForgetPassword(store PasswordStore, remaining []Profile) error {
	if !previous.RememberPassword {
		return nil
	}
	account := passwordAccount(previous)
	if account == "" {
		return nil
	}
	for _, p := range remaining {
		if p.RememberPassword && passwordAccount(p) == account {
			return nil
		}
	}
	if err := store.Delete(account); err != nil {
		return errors.New("未能从系统中删除已保存的 VNC 密码")
	}
	return nil
}
