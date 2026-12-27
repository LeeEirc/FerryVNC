package desktop

import (
	"context"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type identityWarning struct {
	app.TrustRequest
	accept chan struct{}
}

func (v *viewer) confirm(ctx context.Context, request app.TrustRequest) error {
	w := &identityWarning{TrustRequest: request, accept: make(chan struct{})}
	v.cx.Post(func() {
		if ctx.Err() == nil {
			v.warning.Set(w)
		}
	})
	select {
	case <-ctx.Done():
		// A pending handshake can expire while the user checks the key.
		v.cx.Post(func() {
			if v.warning.Get() == w {
				v.warning.Set(nil)
			}
		})
	case <-w.accept:
	}
	return ctx.Err()
}

func (v *viewer) identityPage(w *identityWarning) core.Node {
	cancel := primary(button(w.Kind+"-cancel", "取消连接", nil, v.cancelDial))
	accept := button(w.Kind+"-continue", w.Action, nil, func() {
		if v.warning.Get() == w {
			v.warning.Set(nil)
			close(w.accept)
		}
	})
	cancel.Style.FlexGrow, accept.Style.FlexGrow = 1, 1
	card := core.View{TestID: w.Kind + "-warning", Class: "bg-surface text-text border-border", Style: core.Style{
		Width: core.Pct(100), MaxWidth: core.Pt(500), BorderWidth: 1, CornerRadius: 14, Padding: core.All(24), Gap: 16,
	}, Children: []core.Node{
		row(10, icon(lucide.ShieldAlert(), 22, "text-warning"),
			core.Text{Content: w.Title, Style: panelType}),
		core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			text(w.Address, 14, ink), text(w.Reason, 14, danger), text(w.Details, 13, muted),
		}},
	}}
	if w.Fingerprint != "" {
		card.Children = append(card.Children, w.fingerprints(),
			text("请通过可信渠道向管理员核对指纹。若无法确认，请取消连接，以免将密码或文件发送给冒充的服务器。", 14, ink))
	}
	card.Children = append(card.Children, text(w.Notice, 13, muted), row(12, cancel, accept))
	return core.Scroll{Style: grow, Children: []core.Node{
		core.View{Class: "bg-background", Style: core.Style{MinHeight: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Padding: core.All(16)}, Children: []core.Node{card}},
	}}
}

func (w *identityWarning) fingerprints() core.Node {
	fingerprints := core.View{Class: "bg-background", Style: core.Style{Gap: 7, Padding: core.All(14), CornerRadius: 8}}
	add := func(id, label, value string) {
		fingerprints.Children = append(fingerprints.Children, text(label, 13, muted),
			core.Text{TestID: w.Kind + id, Content: value, Selectable: core.SelectableOn, Style: core.Style{FontFamily: monoFamily, FontSize: 13}})
	}
	label := "证书指纹 · SHA-256"
	switch w.Kind {
	case "ra2":
		label = "RSA 公钥指纹 · SHA-256"
	case "ssh":
		label = "SSH 主机指纹"
		if w.Previous != "" {
			add("-previous", "原指纹", w.Previous)
			label = "新指纹"
		}
	}
	add("-fingerprint", label, w.Fingerprint)
	return fingerprints
}
