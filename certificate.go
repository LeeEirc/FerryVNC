package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"golang.org/x/crypto/ssh"
)

type identityWarning struct {
	id, title, address, reason, details   string
	fingerprint, previous, notice, action string
	accept                                chan struct{}
}

// Wait outside the failed handshake, so the user can verify the fingerprint
// without a network deadline or an open connection.
func (v *viewer) confirm(ctx context.Context, w *identityWarning) error {
	w.accept = make(chan struct{})
	v.cx.Post(func() {
		if ctx.Err() == nil {
			v.warning.Set(w)
		}
	})
	select {
	case <-ctx.Done():
	case <-w.accept:
	}
	return ctx.Err()
}

func (v *viewer) dialWithSSH(ctx context.Context, address string, opt session.Options) (*session.Session, error) {
	for {
		s, err := session.Dial(ctx, address, opt)
		var host *proxy.HostKeyWarning
		if !errors.As(err, &host) {
			return s, err
		}
		w := &identityWarning{
			id: "ssh", title: "首次连接 SSH 服务器", address: host.Address,
			reason: "尚未信任这台 SSH 服务器。", details: "主机密钥类型  " + host.Key.Type(),
			fingerprint: ssh.FingerprintSHA256(host.Key), action: "信任并保存",
			notice: "FerryVNC 将记住此主机和端口的指纹。指纹相同时不再询问。",
		}
		if len(host.Previous) > 0 {
			w.title, w.action = "SSH 主机密钥已变化", "信任并更新"
			w.reason = "服务器可能更换了密钥，也可能有人正在冒充它。"
			w.previous = strings.Join(host.Previous, "\n")
			w.notice = "更新后 FerryVNC 将使用新指纹验证此主机和端口。"
		}
		if err := v.confirm(ctx, w); err != nil {
			return nil, err
		}
		if err := host.Save(); err != nil {
			return nil, fmt.Errorf("无法保存 SSH 主机指纹：%w", err)
		}
	}
}

func (v *viewer) dial(ctx context.Context, address string, opt session.Options) (*session.Session, error) {
	s, err := v.dialWithSSH(ctx, address, opt)
	if opt.RequireTLS && errors.Is(err, rfb.ErrSecurity) {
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
	w := &identityWarning{
		id: "certificate", title: "无法验证服务器身份", address: address, reason: reason,
		details:     "证书有效期  " + leaf.NotBefore.Local().Format(time.DateOnly) + " 至 " + leaf.NotAfter.Local().Format(time.DateOnly),
		fingerprint: fmt.Sprintf("%x\n%x", pin[:16], pin[16:]), action: "仅本次继续",
		notice: "继续后仅本次信任这张证书，下次连接会重新验证。",
	}
	if err := v.confirm(ctx, w); err != nil {
		return nil, err
	}
	opt.CertificatePin = &pin
	s, err = v.dialWithSSH(ctx, address, opt)
	switch {
	case errors.Is(err, rfb.ErrCertificateChanged):
		return nil, errors.New("服务器证书已变化，与刚才确认的指纹不一致。请重新核对服务器身份。")
	case errors.Is(err, rfb.ErrSecurity):
		return nil, errors.New("服务器未能再次协商 TLS，已停止连接。")
	}
	return s, err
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

func (v *viewer) identityPage(w *identityWarning) core.Node {
	cancel := primary(button(w.id+"-cancel", "取消连接", nil, v.cancelDial))
	accept := button(w.id+"-continue", w.action, nil, func() {
		if v.warning.Get() == w {
			v.warning.Set(nil)
			close(w.accept)
		}
	})
	cancel.Style.FlexGrow, accept.Style.FlexGrow = 1, 1
	fingerprints := core.View{Style: core.Style{Gap: 7, Background: soft, Padding: core.All(14), CornerRadius: 8}}
	add := func(id, label, value string) {
		fingerprints.Children = append(fingerprints.Children, text(label, 13, muted),
			core.Text{TestID: w.id + id, Content: value, Style: core.Style{FontFamily: "Menlo, Consolas, monospace", FontSize: 13, Color: ink}})
	}
	label := "证书指纹 · SHA-256"
	if w.id == "ssh" {
		label = "SSH 主机指纹"
		if w.previous != "" {
			add("-previous", "原指纹", w.previous)
			label = "新指纹"
		}
	}
	add("-fingerprint", label, w.fingerprint)
	card := core.View{TestID: w.id + "-warning", Style: core.Style{
		Width: core.Pt(500), Background: white, CornerRadius: 14, Padding: core.All(28), Gap: 18,
	}, Children: []core.Node{
		row(10, icon(lucide.ShieldAlert(), 25, core.RGB(0xa05408)),
			core.Text{Content: w.title, Style: core.Style{FontSize: 22, FontWeight: core.FontWeightSemibold, Color: ink}}),
		core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			text(w.address, 16, ink), text(w.reason, 14, danger), text(w.details, 13, muted),
		}},
		fingerprints,
		text("请通过可信渠道向管理员核对指纹。若无法确认，请取消连接，以免将密码或文件发送给冒充的服务器。", 14, ink),
		text(w.notice, 13, muted),
		row(12, cancel, accept),
	}}
	return core.Scroll{Style: grow, Children: []core.Node{
		core.View{Style: core.Style{MinHeight: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Background: soft, Padding: core.All(20)}, Children: []core.Node{card}},
	}}
}
