package desktop

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type transferLimits struct {
	upload, download int // KiB/s, 0 is unlimited
}

func parseTransferLimit(value string) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	n, err := strconv.ParseUint(value, 10, 31)
	if err != nil {
		return -1
	}
	return int(n)
}

func limitValue(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func (p *filePanel) limitControl(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	b := iconButton("transfer-limits", "传输限速", lucide.Gauge(), func() { p.blur(); open.Set(true) })
	b.Selected = func() bool { return p.limits.Get() != (transferLimits{}) }
	b.Class += " selected:bg-secondary selected:text-accent"
	b.Tooltip = core.Text{Class: ink, Style: hintType, ContentFunc: func() string {
		l := p.limits.Get()
		label := "传输限速"
		if l.upload > 0 {
			label += " · 上传 " + limitValue(l.upload) + " KiB/s"
		}
		if l.download > 0 {
			label += " · 下载 " + limitValue(l.download) + " KiB/s"
		}
		return label
	}}
	dialog := core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		l := p.limits.GetUntracked()
		up := core.NewSignal(cx, limitValue(l.upload))
		down := core.NewSignal(cx, limitValue(l.download))
		invalid := func() bool { return parseTransferLimit(up.Get()) < 0 || parseTransferLimit(down.Get()) < 0 }
		dismiss := func() { open.Set(false) }
		apply := func() {
			if invalid() {
				return
			}
			l := transferLimits{upload: parseTransferLimit(up.Get()), download: parseTransferLimit(down.Get())}
			p.s.SetTransferLimits(l.upload, l.download)
			p.limits.Set(l)
			dismiss()
		}
		section := func(id, label string, value *core.Signal[string]) core.Node {
			f := field(id, "不限速", value)
			f.Label = label
			f.Style.Width = core.Pt(124)
			f.Invalid = func() bool { return parseTransferLimit(value.Get()) < 0 }
			f.OnSubmit = func(string) { apply() }
			return core.View{Style: core.Style{Gap: 7}, Children: []core.Node{
				row(6, text(label, 13, ink), core.View{Style: grow}, f, text("KiB/s", 12, muted)),
				row(4, presetButton(id+"-off", "不限速", "", value),
					presetButton(id+"-256", "256 KiB/s", "256", value),
					presetButton(id+"-1024", "1 MiB/s", "1024", value),
					presetButton(id+"-5120", "5 MiB/s", "5120", value)),
			}}
		}
		save := primary(button("apply-limits", "应用", nil, apply))
		save.Disabled = invalid
		hint := core.Dynamic(func(*core.Scope) core.Node {
			if invalid() {
				return text("请输入 0–2147483647 的整数，0 或留空表示不限速。", 12, danger)
			}
			return text("按压缩后的文件数据计量，0 或留空表示不限速。与桌面共用连接时，下载限速也会影响画面刷新。", 12, muted)
		})
		return sessionDialog("limits-dialog", "传输限速", dismiss,
			section("upload-limit", "上传上限", up), section("download-limit", "下载上限", down), hint,
			row(6, text("立即作用于本次会话", 12, muted), core.View{Style: grow}, button("cancel-limits", "取消", nil, dismiss), save))
	}}
	return core.Group{b, dialog}
}
