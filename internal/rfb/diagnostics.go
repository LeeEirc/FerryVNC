package rfb

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
)

// Diagnostics contains only protocol identifiers and the handshake stage.
// No address, credentials, server strings or raw handshake data are retained.
type Diagnostics struct {
	Stage, Failure                     string
	MissingAnonymousTLS                bool
	Negotiated                         Negotiation
	Offered, Continue, VeNCrypt, Tight []uint32
}

// Report a local reason, never err.Error(). A server may put arbitrary
// strings in its failure reply, including private data.
func failureReason(err error) string {
	var cert *tls.CertificateVerificationError
	var network net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "已取消"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout():
		return "连接超时"
	case errors.Is(err, anontls.ErrUnavailable):
		return "GnuTLS 运行库不可用"
	case errors.Is(err, ErrCertificateChanged):
		return "证书已变化"
	case errors.As(err, &cert):
		return "证书未通过验证"
	case errors.Is(err, ErrTLS):
		return "TLS 握手失败"
	case errors.Is(err, ErrUsernameRequired):
		return "需要用户名"
	case errors.Is(err, ErrAuth):
		return "登录未通过"
	case errors.Is(err, errAppleUnavailable):
		return "高性能模式不可用，尝试标准 VNC"
	case errors.Is(err, errRetryPlain):
		return "将重连并尝试其他认证方式"
	case errors.Is(err, ErrSecurity):
		return "没有符合当前设置的认证方式"
	case errors.Is(err, ErrProtocol):
		return "协议版本或报文不受支持"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "服务端提前断开"
	default:
		return "未完成"
	}
}

func isMSLogon(method uint32) bool {
	switch method {
	case secMSLogonII, secMSLogonIII, secMSLogonIV, secMSLogonLegacy:
		return true
	}
	return false
}

func (n Negotiation) MSLogon() bool { return isMSLogon(n.SecurityType) }

func (n Negotiation) AnonymousTLS() bool {
	return n.VeNCrypt && n.SecurityType >= subTLSNone && n.SecurityType <= subTLSPlain
}

// TLSVNC specifically uses a VNC password inside anonymous TLS.
func (n Negotiation) TLSVNC() bool {
	return n.VeNCrypt && n.SecurityType == subTLSVNC
}

// CanSelectX11VNCFiles allows an explicit dialect choice on a standard
// RFB greeting. Login methods do not advertise file extensions. Never
// override Type 17 or infer compatibility from a nonstandard greeting.
func (n Negotiation) CanSelectX11VNCFiles() bool {
	return !n.KasmVNC && !n.UltraVNC && n.AdvertisedMajor == 3 &&
		n.AdvertisedMinor == n.Minor && (n.Minor == 3 || n.Minor == 7 || n.Minor == 8)
}

// EncryptsDesktop describes the negotiated RFB stream, independent of
// certificate trust and any external proxy or tunnel.
func (n Negotiation) EncryptsDesktop() bool {
	return n.AppleHighPerformance() || (RA2Identity{SecurityType: n.SecurityType}).FullEncryption() ||
		n.VeNCrypt && n.SecurityType >= subTLSNone && n.SecurityType <= subX509Plain
}

// SecurityName also names common unsupported offers. Recognition alone
// never makes a method eligible for selection.
func SecurityName(code uint32) string {
	if name := (RA2Identity{SecurityType: code}).Name(); name != "" {
		return name
	}
	switch code {
	case secNone:
		return "无认证"
	case secVNC:
		return "VNC 密码"
	case secTight:
		return "Tight"
	case secUltra:
		return "UltraVNC"
	case secVeNCrypt:
		return "VeNCrypt"
	case secAppleSRP:
		return "Apple SRP"
	case secApple:
		return "Apple 屏幕共享"
	case 13:
		return "RA2 两步认证"
	case 133:
		return "RA2_256 两步认证"
	case 18:
		return "TLS"
	case 20:
		return "SASL"
	case 22:
		return "XVP"
	case 112:
		return "MS-Logon I"
	case 114, 115:
		return "SecureVNCPlugin"
	case secMSLogonII:
		return "MS-Logon II"
	case secMSLogonIII:
		return "MS-Logon III"
	case secMSLogonIV:
		return "MS-Logon IV"
	case secMSLogonLegacy:
		return "MS-Logon（旧版）"
	case 256:
		return "Plain"
	case subTLSNone:
		return "TLSNone"
	case subTLSVNC:
		return "TLSVNC"
	case subTLSPlain:
		return "TLSPlain"
	case subX509None:
		return "X509None"
	case subX509VNC:
		return "X509VNC"
	case subX509Plain:
		return "X509Plain"
	}
	return fmt.Sprintf("类型 %d", code)
}

// Authentication names the user-facing login, independently of any inner
// RFB compatibility handshake.
func (n Negotiation) Authentication() string {
	if n.KasmVNC {
		return "HTTPS Basic"
	}
	return SecurityName(n.SecurityType)
}
