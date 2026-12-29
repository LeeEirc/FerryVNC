package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/anontls"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
)

func TestLoginErrorNetwork(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&net.DNSError{Name: "private.invalid", IsNotFound: true}, "无法解析主机名"},
		{context.DeadlineExceeded, "连接超时"},
		{os.ErrDeadlineExceeded, "连接超时"},
		{os.NewSyscallError("connect", syscall.ECONNREFUSED), "拒绝连接"},
		{syscall.EHOSTUNREACH, "无法到达"},
		{syscall.ENETUNREACH, "无法到达"},
		{syscall.ECONNRESET, "协商期间断开"},
		{io.EOF, "协商期间断开"},
		{io.ErrUnexpectedEOF, "协商期间断开"},
		{errors.New("private"), "网络连接失败"},
	} {
		op := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 5900}, Err: tc.err}
		got := loginError(fmt.Errorf("private: %w", op), rfb.AuthAuto)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "private") || strings.Contains(got, "192.0.2.1") {
			t.Errorf("%v: got %q, want %q without network details", tc.err, got, tc.want)
		}
	}
	if runtime.GOOS == "windows" {
		for code, want := range map[syscall.Errno]string{
			10051: "无法到达", 10054: "协商期间断开", 10060: "连接超时", 10061: "拒绝连接", 10065: "无法到达",
		} {
			if got := loginError(os.NewSyscallError("connectex", code), rfb.AuthAuto); !strings.Contains(got, want) {
				t.Errorf("Winsock %d: got %q, want %q", code, got, want)
			}
		}
	}
}

func TestLoginErrorKeepsFailureContext(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w：%w", session.ErrSeparateDownloads, io.EOF), "独立下载"},
		{fmt.Errorf("无法连接 SSH 网关：%w", syscall.ECONNREFUSED), "SSH 网关"},
		{fmt.Errorf("SSH 握手或认证失败：%w", io.EOF), "SSH 握手"},
		{fmt.Errorf("无法打开 SSH 私钥：%w", errors.New("private")), "SSH 私钥"},
		{&net.OpError{Op: "socks connect", Err: syscall.ECONNREFUSED}, "SOCKS5"},
		{errors.New("严格 TLS 模式拒绝连接：证书已过期或尚未生效。"), "证书已过期"},
		{fmt.Errorf("%w: %w", rfb.ErrTLS, anontls.ErrUnavailable), "GnuTLS"},
		{fmt.Errorf("%w: private %w", rfb.ErrSecurity, anontls.ErrUnavailable), "GnuTLS"},
		{fmt.Errorf("%w: %w", rfb.ErrTLS, io.EOF), "TLS 握手失败"},
		{fmt.Errorf("%w: private", rfb.ErrProtocol), "VNC 协议"},
		{fmt.Errorf("%w: private", rfb.ErrAuth), "认证失败"},
		{rfb.ErrUsernameRequired, "用户名"},
		{rfb.ErrSecurity, "RA2"},
	} {
		got := loginError(tc.err, rfb.AuthRA2)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "private") {
			t.Errorf("%v: got %q, want %q without raw details", tc.err, got, tc.want)
		}
	}
}

func TestNegotiationErrorUsesOnlyFinalOffer(t *testing.T) {
	for _, tc := range []struct {
		report rfb.Diagnostics
		want   string
	}{
		{rfb.Diagnostics{Offered: []uint32{20}}, "SASL"},
		{rfb.Diagnostics{Offered: []uint32{17}, Continue: []uint32{114}}, "SecureVNCPlugin"},
		{rfb.Diagnostics{Offered: []uint32{16}, Tight: []uint32{129}}, "UnixLogin"},
		{rfb.Diagnostics{VeNCrypt: []uint32{256}}, "X509Plain"},
		{rfb.Diagnostics{Negotiated: rfb.Negotiation{AdvertisedMajor: 4, AdvertisedMinor: 1, Minor: 8}}, "标准 VNC 直连"},
		{rfb.Diagnostics{Offered: []uint32{133, 13}}, "两步认证"},
		{rfb.Diagnostics{Offered: []uint32{133, 13, 129}}, "没有可用"},
		{rfb.Diagnostics{Offered: []uint32{129}}, "没有可用"},
		{rfb.Diagnostics{Offered: []uint32{20, 2}}, "没有可用"},
	} {
		reports := []rfb.Diagnostics{{Offered: []uint32{13}}, tc.report}
		err := fmt.Errorf("%w: private", rfb.ErrSecurity)
		if got := negotiationError(err, rfb.AuthAuto, reports); !strings.Contains(got, tc.want) || strings.Contains(got, "private") {
			t.Errorf("got %q want %q", got, tc.want)
		}
		if got := negotiationError(err, rfb.AuthVNC, reports); !strings.Contains(got, "VNC 密码") {
			t.Error(got)
		}
	}
}
