// FerryVNC is a native, single-session VNC viewer.
package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func main() {
	nsgo.Run(Root, nsgo.WindowSize(1120, 740), nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 850, MinHeight: 560}))
}

type viewer struct {
	panel                           *filePanel
	reviews                         map[profile]uploadReview
	cx                              *core.Scope
	life                            context.Context
	host, port, user, password, msg *core.Signal[string]
	tls, files, busy                *core.Signal[bool]
	active                          *core.Signal[*session.Session]
	favorites                       *core.Signal[[]profile]
	cancel                          context.CancelFunc
	attempt                         int
}

func Root(cx *core.Scope) core.Node {
	desktop.SetTitle(cx, "FerryVNC")
	v := &viewer{cx: cx, life: cx.Context(), reviews: make(map[profile]uploadReview),
		host: core.NewSignal(cx, ""), port: core.NewSignal(cx, "5900"), user: core.NewSignal(cx, ""), password: core.NewSignal(cx, ""),
		msg: core.NewSignal(cx, ""), tls: core.NewSignal(cx, false), files: core.NewSignal(cx, false), busy: core.NewSignal(cx, false),
		active: core.NewSignal[*session.Session](cx, nil), favorites: core.NewSignalFunc[[]profile](cx, nil, nil),
	}
	profiles, err := loadProfiles()
	if err != nil {
		v.msg.Set("无法读取收藏：" + err.Error())
	} else {
		v.favorites.Set(profiles)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if s := v.active.Get(); s != nil {
			return v.desktop(cx, s)
		}
		return v.login()
	})
}

func (v *viewer) profile() profile {
	return profile{Host: v.host.Get(), Port: v.port.Get(), User: v.user.Get(), TLS: v.tls.Get(), Files: v.files.Get()}
}
func (v *viewer) choose(p profile) {
	v.host.Set(p.Host)
	v.port.Set(p.Port)
	v.user.Set(p.User)
	v.tls.Set(p.TLS)
	v.files.Set(p.Files)
	v.password.Set("")
	v.msg.Set("")
}
func (v *viewer) favorite(p profile) {
	if _, err := p.address(); err != nil {
		v.msg.Set(err.Error())
		return
	}
	list := slices.Clone(v.favorites.Get())
	if i := slices.Index(list, p); i >= 0 {
		list = slices.Delete(list, i, i+1)
	} else {
		list = append(list, p)
	}
	if err := saveProfiles(list); err != nil {
		v.msg.Set(err.Error())
		return
	}
	v.favorites.Set(list)
	v.msg.Set("")
}

func (v *viewer) connect() {
	if v.busy.Get() || v.active.Get() != nil {
		return
	}
	p := v.profile()
	address, err := p.address()
	if err != nil {
		v.msg.Set(err.Error())
		return
	}
	options := session.Options{User: p.User, Password: v.password.Get(), RequireTLS: p.TLS, Files: p.Files}
	v.password.Set("")
	v.busy.Set(true)
	v.msg.Set("")
	v.attempt++
	attempt := v.attempt
	ctx, cancel := context.WithCancel(v.life)
	v.cancel = cancel
	go func() {
		s, err := session.Dial(ctx, address, options)
		v.cx.Post(func() {
			if attempt != v.attempt {
				return
			}
			v.busy.Set(false)
			if err != nil {
				cancel()
				v.msg.Set("连接失败，" + err.Error())
				return
			}
			v.active.Set(s)
		})
		if err != nil {
			return
		}
		<-s.Done()
		s.Close()
		v.cx.Post(func() {
			if v.active.Get() != s {
				return
			}
			v.active.Set(nil)
			cancel()
			if s.Err() != context.Canceled {
				v.msg.Set(fmt.Sprintf("已断开，%v", s.Err()))
			}
			if v.panel != nil {
				for _, task := range v.panel.tasks {
					st := task.Status()
					if st.State == session.Unknown {
						v.reviews[p] = uploadReview{target: st.Remote, temporary: st.Temporary}
						v.msg.Set(st.Err.Error())
						break
					}
					if st.Upload && st.Err != nil && st.State != session.Skipped && st.State != session.Paused {
						v.msg.Set(fileError(st.Err))
					}
				}
				v.panel = nil
			}
		})
	}()
}

func (v *viewer) cancelDial() {
	v.attempt++
	v.cancel()
	v.busy.Set(false)
}

func (v *viewer) login() core.Node {
	host, port := field("host", "主机名或 IP 地址", v.host), field("port", "5900", v.port)
	user, pass := field("user", "可选", v.user), field("password", "仅用于本次连接", v.password)
	host.AutoFocus = true
	pass.Masked = true
	for _, f := range []*core.Input{&host, &port, &user, &pass} {
		f.Disabled = v.busy.Get
		f.OnSubmit = func(string) { v.connect() }
	}
	portField := labeled("端口", port)
	portField.Style.FlexBasis = core.Pt(92)
	portField.Style.FlexGrow = 0
	save := button("favorite", "收藏", lucide.Star(), func() { v.favorite(v.profile()) })
	save.Disabled = v.busy.Get
	save.Style.Color = teal
	heading := core.Text{Content: "连接远程桌面", Style: core.Style{FontSize: 24, FontWeight: core.FontWeightSemibold, Color: ink, FlexGrow: 1}}
	connect := core.Dynamic(func(*core.Scope) core.Node {
		if v.busy.Get() {
			return button("cancel", "连接中 · 取消", lucide.X(), v.cancelDial)
		}
		b := primary(button("connect", "连接", lucide.ArrowRight(), v.connect))
		b.Style.Height = core.Pt(42)
		return b
	})
	form := core.View{Style: core.Style{Gap: 21, Width: core.Pt(460)}, Children: []core.Node{
		row(12, heading, save),
		row(14, labeled("主机", host), portField),
		row(14, labeled("用户名", user), labeled("密码", pass)),
		row(10, toggle("tls", "要求 TLS", v.tls, v.busy.Get), toggle("enable-files", "x11vnc 文件传输", v.files, v.busy.Get)),
		core.Text{Style: core.Style{FontSize: 13, Color: muted}, ContentFunc: func() string {
			if v.tls.Get() {
				return "仅允许使用受信证书的 VeNCrypt 连接。"
			}
			return "普通 VNC 可能使用明文。请只在可信网络或加密隧道中连接。"
		}},
		connect,
		core.Show{When: func() bool { return v.msg.Get() != "" }, Then: func(*core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				core.Text{TestID: "error", ContentFunc: v.msg.Get, Style: core.Style{Color: danger, FontSize: 13}},
				core.Show{When: v.files.Get, Then: func(*core.Scope) core.Node {
					return button("desktop-only", "仅连接桌面", lucide.Monitor(), func() { v.files.Set(false); v.connect() })
				}},
			}}
		}},
	}}
	return core.View{Style: core.Style{Direction: core.Row, FlexGrow: 1, Background: white}, Children: []core.Node{
		v.sidebar(), core.Scroll{Style: grow, Children: []core.Node{core.View{Style: core.Style{MinHeight: core.Pct(100), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(36)}, Children: []core.Node{form}}}},
	}}
}

func (v *viewer) sidebar() core.Node {
	brand := row(10, icon(lucide.MonitorUp(), 25, teal), core.Text{Content: "FerryVNC", Style: core.Style{FontSize: 21, FontWeight: core.FontWeightBold, Color: ink}})
	fresh := primary(button("new", "新建连接", lucide.Network(), func() { v.choose(profile{Port: "5900"}) }))
	fresh.Disabled = v.busy.Get
	return core.View{Style: core.Style{Width: core.Pt(248), Gap: 26, Background: soft, Padding: core.Symmetric(34, 20)}, Children: []core.Node{
		brand, fresh, core.View{Style: core.Style{Gap: 13, FlexGrow: 1}, Children: []core.Node{
			row(7, icon(lucide.Star(), 15, muted), text("收藏的连接", 13, muted)),
			core.Dynamic(func(*core.Scope) core.Node {
				list := v.favorites.Get()
				if len(list) == 0 {
					return text("收藏常用主机后，可在这里快速连接。密码不会保存。", 13, muted)
				}
				var nodes []core.Node
				for _, p := range list {
					address, _ := p.address()
					pick := button("", address, nil, func() { v.choose(p) })
					pick.Style.FlexGrow = 1
					pick.Style.FlexBasis = core.Pt(0)
					pick.Style.JustifyContent = core.JustifyStart
					remove := button("", "移除", nil, func() { v.favorite(p) })
					pick.Disabled = v.busy.Get
					remove.Disabled = v.busy.Get
					nodes = append(nodes, row(4, pick, remove))
				}
				return core.Scroll{Style: grow, Children: nodes}
			}),
		}},
		text("FerryVNC  "+cmp.Or(core.App().Version, "dev"), 12, muted),
	}}
}
