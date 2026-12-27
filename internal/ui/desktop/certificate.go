package desktop

import (
	"context"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type identityWarning struct {
	app.TrustRequest
	accept chan bool
}

// Keep approval local to this attempt. A failed or cancelled login, or a
// successful negotiation without a desktop frame, must not change the device.
type deviceApproval struct {
	saved    app.Profile
	approved app.ServerIdentity
}

func (v *viewer) deviceApproval(p app.Profile) *deviceApproval {
	if v.center == nil || p.ID == "" {
		return nil
	}
	// A session-only username survives retries without becoming the device
	// username. Check the original device login and route on every attempt.
	if original := v.deviceOrigin; original != nil {
		if strings.TrimSpace(original.User) == "" {
			p.User = original.User
		}
		if original.ID != p.ID || !original.SameLogin(p) {
			return nil
		}
		if v.external {
			return &deviceApproval{saved: *original}
		}
	}
	if v.external {
		return nil
	}
	saved, ok := v.center.savedDevice(p.ID)
	if !ok || !saved.SameLogin(p) {
		return nil
	}
	return &deviceApproval{saved: saved}
}

func (v *viewer) confirmDevice(ctx context.Context, request app.TrustRequest, device *deviceApproval) error {
	if device == nil || (request.Kind != "ra2" && request.Kind != "certificate") || request.Fingerprint == "" {
		return v.confirm(ctx, request)
	}
	next := app.ServerIdentity{Method: request.RememberAs, Fingerprint: request.Fingerprint}
	old := device.saved.Identity
	if next.Method != "" && old == next {
		device.approved = next
		return ctx.Err()
	}
	if old.Fingerprint != "" && (old.Fingerprint != next.Fingerprint || next.Method != "" && old.Method != next.Method) {
		request.Previous = old.Method + "\n" + old.Fingerprint
		request.Title = "服务器指纹或认证方式已变化"
		request.Reason += " 请核实服务器是否更换了密钥、证书或认证方式。"
	}
	if v.external || next.Method == "" {
		return v.confirm(ctx, request)
	}
	request.Notice = "选择记住后，首次显示桌面时才会保存指纹。下次遇到相同的认证方式和指纹时不再询问。"
	remember, err := v.askIdentity(ctx, request)
	if err == nil && remember {
		device.approved = next
	}
	return err
}

func (v *viewer) confirm(ctx context.Context, request app.TrustRequest) error {
	request.RememberAs = ""
	_, err := v.askIdentity(ctx, request)
	return err
}

func (v *viewer) askIdentity(ctx context.Context, request app.TrustRequest) (bool, error) {
	w := &identityWarning{TrustRequest: request, accept: make(chan bool, 1)}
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
		return false, ctx.Err()
	case remember := <-w.accept:
		return remember, ctx.Err()
	}
}

func (v *viewer) identityPage(w *identityWarning) core.Node {
	cancel := primary(button(w.Kind+"-cancel", "取消连接", nil, v.cancelDial))
	approve := func(remember bool) {
		if v.warning.Get() == w {
			v.warning.Set(nil)
			w.accept <- remember
		}
	}
	accept := button(w.Kind+"-continue", w.Action, nil, func() { approve(false) })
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
	if w.RememberAs != "" {
		label := "已核对，记住此设备的指纹"
		if w.Previous != "" {
			label = "已核对，更新此设备的指纹"
		}
		card.Children = append(card.Children, button(w.Kind+"-remember", label, nil, func() { approve(true) }))
	}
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
	}
	if w.Previous != "" {
		add("-previous", "原指纹", w.Previous)
		label = "新指纹"
	}
	add("-fingerprint", label, w.Fingerprint)
	return fingerprints
}
