package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Keep a reminder, never the operation itself.
type fileReview struct {
	target, note string
	unfinished   int
	others       []uvft.PendingUpload
}

func uploadNote(part uvft.PendingUpload, unknown bool) string {
	if unknown {
		return "上传改名结果待确认，请核对后再操作。\n目标 " + part.Remote + "\n临时文件 " + part.Temporary
	}
	return "上传未完成，目标 " + part.Remote + "\n可能残留临时文件 " + part.Temporary
}

func (r fileReview) message() string {
	var lines []string
	if r.unfinished > 0 {
		lines = append(lines, fmt.Sprintf("%d 个文件任务未完成，重连不会自动恢复。", r.unfinished))
	}
	if r.note != "" {
		lines = append(lines, r.note)
	}
	if n := len(r.others); n > 0 {
		lines = append(lines, fmt.Sprintf("另有 %d 个临时文件路径，请在任务列表中核对。", n))
	}
	return strings.Join(lines, "\n")
}

// The panel belongs to the desktop scope. Hiding it only disposes its views.
type filePanel struct {
	review                             fileReview
	blur, onReviewed                   func()
	cx                                 *core.Scope
	ctx                                context.Context
	s                                  *session.Session
	open, busy, editing                *core.Signal[bool]
	dir, draft, child, problem, action *core.Signal[string]
	entries                            *core.Signal[[]uvft.Entry]
	selected                           map[string]bool
	selection, revision, unsupported   *core.Signal[int]
	tasks                              []*session.Task
	details                            *core.Signal[*session.Task]
	listed                             bool
}

func newPanel(cx *core.Scope, s *session.Session, blur func()) *filePanel {
	p := &filePanel{cx: cx, blur: blur, ctx: cx.Context(), s: s,
		open: core.NewSignal(cx, false), busy: core.NewSignal(cx, false), editing: core.NewSignal(cx, false), action: core.NewSignal(cx, ""),
		dir: core.NewSignal(cx, "/"), draft: core.NewSignal(cx, "/"), child: core.NewSignal(cx, ""), problem: core.NewSignal(cx, ""),
		entries: core.NewSignalFunc[[]uvft.Entry](cx, nil, nil), selected: make(map[string]bool),
		selection: core.NewSignal(cx, 0), revision: core.NewSignal(cx, 0), unsupported: core.NewSignal(cx, 0),
		details: core.NewSignal[*session.Task](cx, nil),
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

// A path draft and the directory behind the current rows may differ.
func (p *filePanel) directoryLocked() bool { return p.busy.Get() || p.editing.Get() }

func (p *filePanel) toggle() {
	p.action.Set("")
	p.open.Set(!p.open.Get())
	if p.open.Get() && !p.listed && !p.directoryLocked() {
		p.load(p.dir.Get(), nil)
	}
}

func (p *filePanel) load(dir string, change func() error) {
	if p.busy.Get() {
		return
	}
	p.busy.Set(true)
	p.action.Set("")
	p.problem.Set("")
	go func() {
		var err error
		if change != nil {
			err = change()
		}
		applied := change != nil && err == nil
		var entries []uvft.Entry
		var unsupported int
		if err == nil {
			entries, err = p.s.List(p.ctx, dir)
			total := len(entries)
			entries = slices.DeleteFunc(entries, func(e uvft.Entry) bool { return uvft.CheckName(e.Name) != nil })
			unsupported = total - len(entries)
		}
		p.cx.Post(func() {
			defer p.busy.Set(false)
			if err != nil {
				msg := fileError(err)
				if applied {
					msg = "操作已完成，目录刷新失败，请重新刷新。\n" + msg
				}
				p.problem.Set(msg)
				if !applied && !errors.Is(err, uvft.ErrEntryChanged) {
					return
				}
				// The old listing no longer describes the remote directory.
				entries = nil
			}
			p.listed = err == nil
			p.dir.Set(dir)
			p.unsupported.Set(unsupported)
			p.entries.Set(entries)
			p.editing.Set(false)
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

func (p *filePanel) queueUpload(dir, local string, size int64, folder bool) {
	name := filepath.Base(local)
	if err := uvft.CheckName(name); err != nil {
		p.problem.Set(fileError(err))
		return
	}
	p.enqueue(session.File{Upload: true, Dir: folder, Local: local, Remote: path.Join(dir, name), Size: size})
}

func (p *filePanel) uploadFolder() {
	dir := p.dir.Get()
	p.cx.PickDirectories(core.PickDirectoriesOptions{Multiple: true, Title: "上传文件夹到 " + dir + "，略过隐藏项、链接及特殊文件", Button: "上传"}, func(dirs []core.Directory, err error) {
		if err != nil {
			p.problem.Set(fileError(err))
			return
		}
		for _, d := range dirs {
			p.queueUpload(dir, d.Path, 0, true)
		}
	})
}

func (p *filePanel) upload() {
	dir := p.dir.Get()
	p.cx.PickFiles(core.PickFilesOptions{Multiple: true, Title: "上传到 " + dir + "。请确认此目录无其他写入者，并发改名可能覆盖文件。", Button: "上传"}, func(files []core.File, err error) {
		if err != nil {
			p.problem.Set(fileError(err))
			return
		}
		for _, f := range files {
			p.queueUpload(dir, f.Path, f.Size, false)
		}
	})
}

func (p *filePanel) download() {
	dir := p.dir.Get()
	var files []uvft.Entry
	for _, e := range p.entries.Get() {
		if p.selected[e.Name] {
			files = append(files, e)
		}
	}
	save := func(e uvft.Entry, local string) {
		if local != "" {
			p.enqueue(session.File{Dir: e.Dir, Local: local, Remote: path.Join(dir, e.Name), Size: e.Size})
		}
	}
	switch {
	case len(files) == 0:
		return
	case len(files) == 1 && !files[0].Dir:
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

func (p *filePanel) controls(cx *core.Scope) core.Node {
	disabled := func() bool {
		_ = p.revision.Get()
		return p.directoryLocked() || !p.listed || !p.s.FilesAvailable()
	}
	noWrite := core.NewMemo(cx, func() bool { return disabled() || p.review.target != "" }).Get
	up := button("up", "上一级", lucide.ArrowUp(), func() { p.load(path.Dir(p.dir.Get()), nil) })
	up.Disabled = func() bool { return disabled() || p.dir.Get() == "/" }
	refresh := button("refresh", "刷新", lucide.RefreshCw(), func() { p.load(p.dir.Get(), nil) })
	refresh.Disabled = p.directoryLocked
	mkdir := button("mkdir", "新建目录", lucide.FolderPlus(), func() {
		p.child.Set("")
		p.action.Set("create")
	})
	mkdir.Disabled = noWrite
	upload := primary(button("upload", "上传", lucide.Upload(), p.upload))
	folder := button("upload-folder", "上传文件夹", lucide.FolderUp(), p.uploadFolder)
	upload.Disabled, folder.Disabled = noWrite, noWrite
	download := button("download", "下载", lucide.Download(), p.download)
	download.Disabled = func() bool { return disabled() || p.selection.Get() == 0 }
	download.Style.FlexGrow = 1
	edit := core.Dynamic(func(*core.Scope) core.Node {
		if noWrite() {
			return nil
		}
		if p.action.Get() == "create" {
			return p.editName(uvft.Entry{})
		}
		if p.selection.Get() != 1 {
			return nil
		}
		for _, item := range p.entries.Get() {
			if p.selected[item.Name] {
				return p.editItem(item)
			}
		}
		return nil
	})
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{row(6, up, refresh, mkdir), row(6, upload, folder, download), edit}}
}

func (p *filePanel) editItem(item uvft.Entry) core.Node {
	name := item.Name
	dir := p.dir.Get()
	switch p.action.Get() {
	case "delete":
		remote := path.Join(dir, name)
		confirm := button("confirm-delete", "确认删除", lucide.Trash(), func() {
			p.load(dir, func() error { return p.s.Delete(p.ctx, dir, item) })
		})
		confirm.Style.Color = danger
		cancel := button("cancel-edit", "取消", nil, func() { p.action.Set("") })
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			text("永久删除远端项目？仅可删除文件或空目录。\n"+remote, 13, danger), row(6, cancel, confirm),
		}}
	case "rename":
		return p.editName(item)
	}
	rename := button("rename", "重命名", lucide.Pencil(), func() { p.child.Set(name); p.action.Set("rename") })
	remove := button("delete", "删除", lucide.Trash(), func() { p.action.Set("delete") })
	remove.Style.Color = danger
	return row(6, rename, remove)
}

func (p *filePanel) editName(item uvft.Entry) core.Node {
	old := item.Name
	dir := p.dir.Get()
	id, label := "create", "创建"
	if old != "" {
		id, label = "confirm-rename", "重命名"
	}
	in := field("child", "新名称", p.child)
	in.AutoFocus = true
	in.Style.FlexGrow = 1
	in.Style.FlexBasis = core.Pt(0)
	submit := func() {
		name := p.child.Get()
		if err := uvft.CheckNewName(name); err != nil {
			p.problem.Set(fileError(err))
			return
		}
		p.load(dir, func() error {
			if old == "" {
				return p.s.Mkdir(p.ctx, dir, name)
			}
			return p.s.Rename(p.ctx, dir, item, name)
		})
	}
	in.OnSubmit = func(string) { submit() }
	cancel := button("cancel-edit", "取消", nil, func() { p.action.Set("") })
	buttons := row(6, in, primary(button(id, label, nil, submit)), cancel)
	if old != "" {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			buttons, text("仅在没有其他写入者的目录中重命名，避免覆盖同名文件。", 12, muted),
		}}
	}
	return buttons
}

func (p *filePanel) location() core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		if p.editing.Get() {
			in := field("path", "/tmp", p.draft)
			in.AutoFocus = true
			in.Style.FlexGrow = 1
			in.Style.FlexBasis = core.Pt(0)
			goTo := func() { p.load(p.draft.Get(), nil) }
			in.OnSubmit = func(string) { goTo() }
			goButton := button("go", "前往", nil, goTo)
			back := button("back", "取消", nil, func() { p.editing.Set(false); p.problem.Set("") })
			in.Disabled, goButton.Disabled, back.Disabled = p.busy.Get, p.busy.Get, p.busy.Get
			return row(6, in, goButton, back)
		}
		dir := p.dir.Get()
		b := button("location", dir, lucide.FolderOpen(), func() {
			p.action.Set("")
			p.draft.Set(dir)
			p.editing.Set(true)
		})
		b.Disabled = p.busy.Get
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
	selectItem := func() {
		p.action.Set("")
		if p.selected[e.Name] {
			delete(p.selected, e.Name)
		} else {
			p.selected[e.Name] = true
		}
		p.selection.Set(len(p.selected))
	}
	b := button("", e.Name, nil, func() {
		if e.Dir {
			p.load(path.Join(p.dir.Get(), e.Name), nil)
			return
		}
		selectItem()
	})
	b.Disabled = p.directoryLocked
	b.Style.Background = white
	if on {
		b.Style.Background = mint
	}
	b.Tooltip = text(e.Name, 13, ink)
	label := core.Text{Content: e.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, Color: ink, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	b.Children = []core.Node{icon(svg, 16, color), label, tail}
	if e.Dir {
		check := lucide.Square()
		if on {
			check = lucide.SquareCheck()
		}
		pick := button("", "选择 "+e.Name, nil, selectItem)
		pick.Children = []core.Node{icon(check, 16, muted)}
		pick.Disabled = p.directoryLocked
		pick.Style.Padding = core.All(7)
		b.Style.FlexGrow = 1
		b.Style.FlexBasis = core.Pt(0)
		return row(3, pick, b)
	}
	return b
}

func (p *filePanel) view(cx *core.Scope) core.Node {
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
	unsupported := core.Dynamic(func(*core.Scope) core.Node {
		if n := p.unsupported.Get(); n > 0 {
			return text(fmt.Sprintf("已隐藏 %d 个名称不受支持的项目", n), 12, muted)
		}
		return nil
	})
	fallback := core.Dynamic(func(*core.Scope) core.Node {
		_ = p.revision.Get()
		switch {
		case !p.s.FilesAvailable():
			return text("文件功能已暂停，请重连后再试", 12, muted)
		case p.s.DownloadFallback():
			return text("独立下载不可用，后续下载使用桌面连接", 12, muted)
		}
		return nil
	})
	list := core.Dynamic(func(*core.Scope) core.Node {
		entries := p.entries.Get()
		return core.List{Style: grow, Count: func() int { return len(entries) }, EstimatedSize: 34, MaxCells: 40,
			Row: func(_ *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(*core.Scope) core.Node { return p.entry(entries[r.Index()]) })
			}}
	})
	return core.View{TestID: "panel", OnMouseDown: func(core.MouseButtonEvent) { p.blur() }, Style: core.Style{Width: core.Pt(370), Padding: core.All(16), Background: white, Gap: 10},
		Children: []core.Node{row(8, title, count), p.location(), p.controls(cx), fallback, errorView, unsupported, list, p.taskView()}}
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
	header := core.Dynamic(func(*core.Scope) core.Node {
		_ = p.revision.Get()
		if r := p.review; r.target != "" {
			note := text(r.message(), 12, danger)
			note.TestID = "upload-review"
			return core.View{Children: []core.Node{note, button("dismiss-review", "已核对", nil, func() {
				p.review = fileReview{}
				if p.onReviewed != nil {
					p.onReviewed()
				}
				p.changed()
			})}}
		}
		if len(p.tasks) == 0 {
			return text("仅向没有其他写入者的目录上传，避免并发改名覆盖文件。", 12, muted)
		}
		return nil
	})
	// The active file is in the reminder. Virtualize the rest of a batch.
	list := core.List{Style: grow, EstimatedSize: 60, Gap: 10, MaxCells: 12, Header: header,
		Count: func() int { _ = p.revision.Get(); return len(p.review.others) + len(p.tasks) },
		Row: func(_ *core.Scope, r core.ListRow) core.Node {
			return core.Dynamic(func(*core.Scope) core.Node {
				_ = p.revision.Get()
				i := r.Index()
				if i >= 0 && i < len(p.review.others) {
					return text(uploadNote(p.review.others[i], false), 12, danger)
				}
				i -= len(p.review.others)
				if i >= 0 && i < len(p.tasks) {
					return p.taskRow(p.tasks[len(p.tasks)-1-i])
				}
				return nil
			})
		}}
	content := core.Dynamic(func(*core.Scope) core.Node {
		t := p.details.Get()
		if t == nil {
			return core.Group{title, list}
		}
		st := t.Status()
		back := button("back-tasks", "返回传输任务", nil, func() { p.details.Set(nil) })
		paths := core.List{Style: grow, EstimatedSize: 60, Gap: 10, MaxCells: 12,
			Count: func() int { return len(st.Pending) },
			Row: func(_ *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(*core.Scope) core.Node {
					part := st.Pending[r.Index()]
					return text(uploadNote(part, st.State == session.Unknown && part.Temporary == st.Temporary), 12, danger)
				})
			}}
		return core.Group{back, paths}
	})
	return core.View{Style: core.Style{Gap: 9, Height: core.Pct(32), Borders: core.Edges{Top: 1}, BorderColor: line, Padding: core.Edges{Top: 12}}, Children: []core.Node{content}}
}

func (p *filePanel) taskRow(t *session.Task) core.Node {
	st := t.Status()
	direction := "下载"
	if st.Upload {
		direction = "上传"
	}
	if st.Dir {
		direction += "文件夹"
	}
	filename := path.Base(st.Remote)
	if st.Dir && st.Upload {
		filename = filepath.Base(st.Local)
	}
	name := direction + " · " + filename
	label := core.Text{Content: name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, Color: ink, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	top := row(6, label, text(string(st.State), 12, teal))
	var action base.Button
	switch {
	case st.State == session.Queued:
		action = button("", "取消排队", nil, func() { p.cancel(t) })
	case st.CanCancel:
		action = button("", "取消", nil, func() { p.cancel(t) })
	case (st.State == session.Failed || st.State == session.Canceled) && !st.FolderCreated && p.s.FilesAvailable() && (!st.Upload || p.review.target == ""):
		action = button("", "重试", nil, func() { p.enqueue(st.File) })
		action.Disabled = p.directoryLocked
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
	if st.Ignored > 0 {
		detail += fmt.Sprintf(" · 已略过 %d 个隐藏项、链接或特殊文件", st.Ignored)
	}
	nodes := []core.Node{top, bar, text(detail, 11, muted)}
	if st.Err != nil {
		msg := fileError(st.Err)
		if n := len(st.Pending); n > 1 {
			nodes = append(nodes, button("", fmt.Sprintf("查看 %d 个临时文件路径", n), nil, func() { p.details.Set(t) }))
		} else if n == 1 && !strings.Contains(msg, st.Temporary) {
			// Opening the next source can fail before its own Offer.
			msg += "\n" + uploadNote(st.Pending[0], false)
		}
		nodes = append(nodes, text(msg, 12, danger))
	}
	return core.View{Style: core.Style{Gap: 4}, Children: nodes}
}
