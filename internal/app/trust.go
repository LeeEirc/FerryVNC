package app

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"golang.org/x/crypto/ssh"
)

// ServerIdentity records a specific fingerprint and its encryption mode.
// This is an exception for a known warning, never a replacement for strict TLS.
type ServerIdentity struct {
	Method, Fingerprint string
}

// TrustRequest describes a server identity or the lack of one without
// exposing credentials or a live connection to the prompt.
type TrustRequest struct {
	Kind, Title, Address, Reason, Details string
	Fingerprint, Previous, Notice, Action string
	RememberAs                            string // Empty for one-time-only warnings and SSH.
}

// Confirm returns nil only after the user explicitly chooses to continue.
// A nil callback rejects untrusted endpoints.
type Confirm func(context.Context, TrustRequest) error

func (c Confirm) ask(ctx context.Context, w TrustRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil {
		return errors.New("未确认服务器身份")
	}
	if err := c(ctx, w); err != nil {
		return err
	}
	// A cancellation can race the user's reply.
	return ctx.Err()
}

func dialWithSSH(ctx context.Context, address string, opt session.Options, confirm Confirm) (*session.Session, error) {
	for {
		s, err := session.Dial(ctx, address, opt)
		var host *proxy.HostKeyWarning
		if !errors.As(err, &host) {
			return s, err
		}
		w := TrustRequest{
			Kind: "ssh", Title: "首次连接 SSH 服务器", Address: host.Address,
			Reason: "尚未信任这台 SSH 服务器。", Details: "主机密钥类型  " + host.Key.Type(),
			Fingerprint: ssh.FingerprintSHA256(host.Key), Action: "信任并保存",
			Notice: "FerryVNC 将记住此主机和端口的指纹。指纹相同时不再询问。",
		}
		if len(host.Previous) > 0 {
			w.Title, w.Action = "SSH 主机密钥已变化", "信任并更新"
			w.Reason = "服务器可能更换了密钥，也可能有人正在冒充它。"
			w.Previous = strings.Join(host.Previous, "\n")
			w.Notice = "更新后 FerryVNC 将使用新指纹验证此主机和端口。"
		}
		if err := confirm.ask(ctx, w); err != nil {
			return nil, err
		}
		if err := host.Save(); err != nil {
			return nil, fmt.Errorf("无法保存 SSH 主机指纹：%w", err)
		}
	}
}

func unverifiedRequest(address string, n rfb.Negotiation) TrustRequest {
	method := rfb.SecurityName(n.SecurityType)
	details := method + " 仅加密登录凭据。画面、键鼠、剪贴板和文件不会加密。"
	if n.AnonymousTLS() {
		details = method + " 使用匿名 TLS 加密整个会话。"
	}
	return TrustRequest{
		Kind: "unverified", Title: "无法验证服务器身份", Address: address,
		Reason: "请仅在可信网络或加密隧道中继续。", Details: details,
		Notice: "确认仅本次有效，断开后不会自动重连。", Action: "仅本次继续",
	}
}

func (c Confirm) unverified(address string, acceptTLSVNC bool) func(context.Context, rfb.Negotiation) error {
	return func(ctx context.Context, n rfb.Negotiation) error {
		if acceptTLSVNC && n.TLSVNC() {
			return ctx.Err()
		}
		return c.ask(ctx, unverifiedRequest(address, n))
	}
}

// Dial confirms login without a verifiable server identity or verifies an
// RSA-AES server key on the same connection before releasing credentials.
// A TLS exception applies only to the exact certificate shown on the first dial.
func Dial(ctx context.Context, address string, opt session.Options, confirm Confirm) (*session.Session, error) {
	if opt.ConfirmUnverified == nil {
		opt.ConfirmUnverified = confirm.unverified(address, opt.AcceptTLSVNC)
	}
	if opt.VerifyRA2 == nil {
		opt.VerifyRA2 = func(ctx context.Context, id rfb.RA2Identity) error {
			w := TrustRequest{
				Kind: "ra2", Title: "核对 VNC 服务器公钥", Address: address,
				Reason:      "VNC 画面、键鼠、剪贴板和文件不会加密。",
				Details:     id.Name() + " 仅在登录时加密用户名和密码。",
				Fingerprint: ra2Fingerprint(id.Fingerprint), Action: "仅本次继续",
				RememberAs: id.Name(),
				Notice:     "仅本次信任此公钥，下次连接需重新核对。",
			}
			if id.FullEncryption() {
				w.Reason = "请通过可信渠道核对服务器公钥指纹。"
				w.Details = id.Name() + " 全程加密登录、画面、键鼠、剪贴板和文件。"
			}
			return confirm.ask(ctx, w)
		}
	}
	s, err := dialWithSSH(ctx, address, opt, confirm)
	if opt.RequireTLS && errors.Is(err, rfb.ErrSecurity) {
		if opt.Auth == rfb.AuthVNC {
			return nil, errors.New("无法协商 X509VNC。严格 TLS 下的 VNC 密码认证需要服务器支持 X509VNC。")
		}
		return nil, errors.New("服务器无法协商受支持的 TLS 连接。请检查服务器配置和高级选项。")
	}
	var failure *tls.CertificateVerificationError
	if !errors.As(err, &failure) || len(failure.UnverifiedCertificates) == 0 {
		return s, err
	}
	reason := certificateReason(failure.Err)
	if opt.RequireTLS {
		return nil, fmt.Errorf("严格 TLS 模式拒绝连接：%s", reason)
	}
	leaf := failure.UnverifiedCertificates[0]
	pin := sha256.Sum256(leaf.Raw)
	w := TrustRequest{
		Kind: "certificate", Title: "无法验证服务器身份", Address: address, Reason: reason,
		Details:     "证书有效期  " + leaf.NotBefore.Local().Format(time.DateOnly) + " 至 " + leaf.NotAfter.Local().Format(time.DateOnly),
		Fingerprint: fmt.Sprintf("%x\n%x", pin[:16], pin[16:]), Action: "仅本次继续",
		Notice: "继续后仅本次信任这张证书，下次连接会重新验证。",
	}
	if rememberCertificate(address, leaf, failure.Err) {
		w.RememberAs = "X.509"
	}
	if err := confirm.ask(ctx, w); err != nil {
		return nil, err
	}
	opt.CertificatePin = &pin
	s, err = dialWithSSH(ctx, address, opt, confirm)
	switch {
	case errors.Is(err, rfb.ErrCertificateChanged):
		return nil, errors.New("服务器证书已变化，与刚才确认的指纹不一致。请重新核对服务器身份。")
	case errors.Is(err, rfb.ErrSecurity):
		return nil, errors.New("服务器未能再次协商 TLS，已停止连接。")
	}
	return s, err
}

// Only an unknown issuer can be remembered. Recheck the host, validity and
// server usage on every visit, even if the platform reported the issuer first.
func rememberCertificate(address string, leaf *x509.Certificate, reason error) bool {
	var unknown x509.UnknownAuthorityError
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" || !errors.As(reason, &unknown) {
		return false
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots})
	return err == nil
}

// Keep groups of eight octets together for comparison on narrow screens.
func ra2Fingerprint(sum [32]byte) string {
	var rows [4]string
	for i := range rows {
		rows[i] = strings.ReplaceAll(fmt.Sprintf("% X", sum[i*8:i*8+8]), " ", ":")
	}
	return strings.Join(rows[:], "\n")
}

func certificateReason(err error) string {
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var authority x509.UnknownAuthorityError
	switch {
	case errors.As(err, &hostname):
		return "证书中的主机名与连接地址不匹配。"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "证书已过期或尚未生效。"
	case errors.As(err, &authority):
		return "系统不信任此证书的签发机构。"
	default:
		return "系统无法验证这张证书。"
	}
}
