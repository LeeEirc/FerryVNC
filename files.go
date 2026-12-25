package main

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Only paths survive a lost rename reply. Never retain or retry the old task.
type uploadReview struct{ target, temporary string }

// The panel belongs to the desktop scope. Hiding it only disposes its views.
type filePanel struct {
	review                        uploadReview
	blur                          func()
	cx                            *core.Scope
	ctx                           context.Context
	s                             *session.Session
	open, busy, editing, creating *core.Signal[bool]
	dir, draft, child, problem    *core.Signal[string]
	entries                       *core.Signal[[]uvft.Entry]
	selected                      map[string]bool
	selection, revision           *core.Signal[int]
	tasks                         []*session.Task
	listed                        bool
}

func newPanel(cx *core.Scope, s *session.Session, blur func()) *filePanel {
	p := &filePanel{cx: cx, blur: blur, ctx: cx.Context(), s: s,
		open: core.NewSignal(cx, false), busy: core.NewSignal(cx, false), editing: core.NewSignal(cx, false), creating: core.NewSignal(cx, false),
		dir: core.NewSignal(cx, "/"), draft: core.NewSignal(cx, "/"), child: core.NewSignal(cx, ""), problem: core.NewSignal(cx, ""),
		entries: core.NewSignalFunc[[]uvft.Entry](cx, nil, nil), selected: make(map[string]bool),
		selection: core.NewSignal(cx, 0), revision: core.NewSignal(cx, 0),
	}
	go func() {
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-s.Done():
				return
			case <-s.Changes():
				cx.Post(p.changed)
			}
		}
	}()
	return p
}

func (p *filePanel) changed() { p.revision.Set(p.revision.Get() + 1) }

func (p *filePanel) toggle() {
	p.open.Set(!p.open.Get())
	if p.open.Get() && !p.listed && !p.busy.Get() {
		p.load(p.dir.Get(), "")
	}
}

func (p *filePanel) load(dir, child string) {
	if p.busy.Get() {
		return
	}
	p.busy.Set(true)
	p.problem.Set("")
	go func() {
		var err error
		if child != "" {
			err = p.s.Mkdir(p.ctx, dir, child)
		}
		var entries []uvft.Entry
		if err == nil {
			entries, err = p.s.List(p.ctx, dir)
		}
		p.cx.Post(func() {
			p.busy.Set(false)
			if err != nil {
				p.problem.Set(fileError(err))
				return
			}
			p.listed = true
			p.dir.Set(dir)
			p.entries.Set(entries)
			p.editing.Set(false)
			p.creating.Set(false)
			p.child.Set("")
			clear(p.selected)
			p.selection.Set(0)
		})
	}()
}

func (p *filePanel) enqueue(f session.File) {
	p.tasks = append(p.tasks, p.s.Enqueue(f))
	p.changed()
}

func (p *filePanel) cancel(t *session.Task) {
	if t.Cancel() {
		if i := slices.Index(p.tasks, t); i >= 0 {
			p.tasks = slices.Delete(p.tasks, i, i+1)
			p.changed()
		}
	}
}

func (p *filePanel) upload() {
	dir := p.dir.Get()
	p.cx.PickFiles(core.PickFilesOptions{Multiple: true, Title: "上传到 " + dir + "。请确认此目录无其他写入者，并发改名可能覆盖文件。", Button: "上传"}, func(files []core.File, err error) {
		if err != nil {
			p.problem.Set(fileError(err))
			return
		}
		for _, f := range files {
			name := filepath.Base(f.Path)
			if err := uvft.CheckName(name); err != nil {
				p.problem.Set(fileError(err))
				continue
			}
			p.enqueue(session.File{Upload: true, Local: f.Path, Remote: path.Join(dir, name), Size: f.Size})
		}
	})
}

func (p *filePanel) download() {
	dir := p.dir.Get()
	var files []uvft.Entry
	for _, e := range p.entries.Get() {
		if p.selected[e.Name] && !e.Dir {
			files = append(files, e)
		}
	}
	save := func(e uvft.Entry, local string) {
		if local != "" {
			p.enqueue(session.File{Local: local, Remote: path.Join(dir, e.Name), Size: e.Size})
		}
	}
	switch len(files) {
	case 0:
		return
	case 1:
		p.cx.ChooseSaveDestination(core.SaveOptions{Name: files[0].Name}, func(local string, err error) {
			if err != nil {
				p.problem.Set(fileError(err))
				return
			}
			save(files[0], local)
		})
	default:
		p.cx.PickDirectories(core.PickDirectoriesOptions{Write: true, Title: "选择下载目录"}, func(dirs []core.Directory, err error) {
			if err != nil {
				p.problem.Set(fileError(err))
				return
			}
			if len(dirs) == 0 || dirs[0].Path == "" {
				return
			}
			for _, e := range files {
				if !filepath.IsLocal(e.Name) || filepath.Base(e.Name) != e.Name {
					p.problem.Set("本机不支持文件名 " + e.Name)
					continue
				}
				save(e, filepath.Join(dirs[0].Path, e.Name))
			}
		})
	}
}

func (p *filePanel) controls() core.Node {
	disabled := func() bool {
		_ = p.revision.Get()
		return p.busy.Get() || !p.listed || !p.s.FilesAvailable()
	}
	up := button("up", "上一级", lucide.ArrowUp(), func() { p.load(path.Dir(p.dir.Get()), "") })
	up.Disabled = func() bool { return disabled() || p.dir.Get() == "/" }
	refresh := button("refresh", "刷新", lucide.RefreshCw(), func() { p.load(p.dir.Get(), "") })
	refresh.Disabled = p.busy.Get
	mkdir := button("mkdir", "新建目录", lucide.FolderPlus(), func() { p.creating.Set(!p.creating.Get()) })
	mkdir.Disabled = disabled
	create := core.Show{When: p.creating.Get, Then: func(*core.Scope) core.Node {
		in := field("child", "子目录名称", p.child)
		in.AutoFocus = true
		in.Style.FlexGrow = 1
		in.Style.FlexBasis = core.Pt(0)
		submit := func() {
			if err := uvft.CheckName(p.child.Get()); err != nil {
				p.problem.Set(fileError(err))
				return
			}
			p.load(p.dir.Get(), p.child.Get())
		}
		in.OnSubmit = func(string) { submit() }
		return row(6, in, primary(button("create", "创建", nil, submit)))
	}}
	upload := primary(button("upload", "上传", lucide.Upload(), p.upload))
	upload.Disabled = disabled
	upload.Style.FlexGrow = 1
	download := button("download", "下载", lucide.Download(), p.download)
	download.Disabled = func() bool { return disabled() || p.selection.Get() == 0 }
	download.Style.FlexGrow = 1
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{row(6, up, refresh, mkdir), create, row(6, upload, download)}}
}

func (p *filePanel) location() core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		if p.editing.Get() {
			in := field("path", "/tmp", p.draft)
			in.AutoFocus = true
			in.Style.FlexGrow = 1
			in.Style.FlexBasis = core.Pt(0)
			goTo := func() { p.load(p.draft.Get(), "") }
			in.OnSubmit = func(string) { goTo() }
			return row(6, in, button("go", "前往", nil, goTo), button("back", "取消", nil, func() { p.editing.Set(false) }))
		}
		dir := p.dir.Get()
		b := button("location", dir, lucide.FolderOpen(), func() { p.draft.Set(dir); p.editing.Set(true) })
		b.Style.JustifyContent = core.JustifyStart
		b.Children[1] = core.Text{Content: dir, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), FontSize: 13, Color: ink}}
		b.Tooltip = text(dir, 13, ink)
		return b
	})
}

func (p *filePanel) entry(e uvft.Entry) core.Node {
	_ = p.selection.Get()
	on := p.selected[e.Name]
	svg := lucide.Square()
	color := muted
	tail := core.Node(text(byteSize(e.Size), 12, muted))
	if e.Dir {
		svg = lucide.Folder()
		color = teal
		tail = icon(lucide.ChevronRight(), 15, muted)
	} else if on {
		svg = lucide.SquareCheck()
		color = teal
	}
	b := button("", e.Name, nil, func() {
		if e.Dir {
			p.load(path.Join(p.dir.Get(), e.Name), "")
			return
		}
		if p.selected[e.Name] {
			delete(p.selected, e.Name)
		} else {
			p.selected[e.Name] = true
		}
		p.selection.Set(len(p.selected))
	})
	b.Disabled = p.busy.Get
	b.Style.Background = white
	if on {
		b.Style.Background = mint
	}
	b.Tooltip = text(e.Name, 13, ink)
	label := core.Text{Content: e.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, Color: ink, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	b.Children = []core.Node{icon(svg, 16, color), label, tail}
	return b
}

func (p *filePanel) view(*core.Scope) core.Node {
	title := core.Text{Content: "远端文件", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold, Color: ink, FlexGrow: 1}}
	count := core.Text{TestID: "count", Style: core.Style{FontSize: 12, Color: muted}, ContentFunc: func() string {
		if p.busy.Get() {
			return "正在读取…"
		}
		return fmt.Sprintf("%d 项 · 已选 %d", len(p.entries.Get()), p.selection.Get())
	}}
	errorView := core.Show{When: func() bool { return p.problem.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{TestID: "file-error", ContentFunc: p.problem.Get, Style: core.Style{FontSize: 12, Color: danger}}
	}}
	list := core.Dynamic(func(*core.Scope) core.Node {
		entries := p.entries.Get()
		return core.List{Style: grow, Count: func() int { return len(entries) }, EstimatedSize: 34, MaxCells: 40,
			Row: func(_ *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(*core.Scope) core.Node { return p.entry(entries[r.Index()]) })
			}}
	})
	return core.View{TestID: "panel", OnMouseDown: func(core.MouseButtonEvent) { p.blur() }, Style: core.Style{Width: core.Pt(370), Padding: core.All(16), Background: white, Gap: 10},
		Children: []core.Node{row(8, title, count), p.location(), p.controls(), errorView, list, p.taskView()}}
}

func byteSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.2f MiB", float64(n)/(1<<20))
}

func (p *filePanel) taskView() core.Node {
	title := core.Text{TestID: "tasks", Style: core.Style{FontSize: 14, FontWeight: core.FontWeightSemibold, Color: ink},
		ContentFunc: func() string { _ = p.revision.Get(); return fmt.Sprintf("传输任务  %d", len(p.tasks)) }}
	return core.View{Style: core.Style{Gap: 9, Height: core.Pct(32), Borders: core.Edges{Top: 1}, BorderColor: line, Padding: core.Edges{Top: 12}}, Children: []core.Node{
		title, core.Scroll{Style: grow, Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			_ = p.revision.Get()
			var nodes []core.Node
			if r := p.review; r.target != "" {
				note := text("上次上传结果待确认，请核对后再操作。\n目标 "+r.target+"\n临时文件 "+r.temporary, 12, danger)
				note.TestID = "upload-review"
				nodes = append(nodes, note, button("dismiss-review", "已核对", nil, func() {
					p.review = uploadReview{}
					p.changed()
				}))
			}
			if len(p.tasks) == 0 && len(nodes) == 0 {
				return text("仅向没有其他写入者的目录上传，避免并发改名覆盖文件。", 12, muted)
			}
			for i := len(p.tasks) - 1; i >= 0; i-- {
				nodes = append(nodes, p.taskRow(p.tasks[i]))
			}
			return core.View{Style: core.Style{Gap: 10}, Children: nodes}
		})}},
	}}
}

func (p *filePanel) taskRow(t *session.Task) core.Node {
	st := t.Status()
	direction := "下载"
	if st.Upload {
		direction = "上传"
	}
	name := direction + " · " + path.Base(st.Remote)
	label := core.Text{Content: name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, Color: ink, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	top := row(6, label, text(string(st.State), 12, teal))
	var action base.Button
	switch {
	case st.State == session.Queued:
		action = button("", "取消排队", nil, func() { p.cancel(t) })
	case st.CanCancel:
		action = button("", "取消", nil, func() { p.cancel(t) })
	case (st.State == session.Failed || st.State == session.Canceled) && p.s.FilesAvailable():
		action = button("", "重试", nil, func() { p.enqueue(st.File) })
	}
	if action.OnPress != nil {
		action.Style.Padding = core.Symmetric(4, 6)
		top.Children = append(top.Children, action)
	}
	ratio := core.Points(0)
	if st.Size > 0 {
		ratio = 100 * core.Points(st.Done) / core.Points(st.Size)
	} else if st.State == session.Completed {
		ratio = 100
	}
	bar := core.View{Style: core.Style{Height: core.Pt(4), CornerRadius: 2, Background: soft}, Children: []core.Node{
		core.View{Style: core.Style{Height: core.Pt(4), Width: core.Pct(float32(ratio)), CornerRadius: 2, Background: teal}},
	}}
	detail := fmt.Sprintf("%s / %s", byteSize(st.Done), byteSize(st.Size))
	nodes := []core.Node{top, bar, text(detail, 11, muted)}
	if st.Err != nil {
		nodes = append(nodes, text(fileError(st.Err), 12, danger))
	}
	return core.View{Style: core.Style{Gap: 4}, Children: nodes}
}
