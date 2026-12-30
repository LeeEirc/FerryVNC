package desktop

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// Only metadata survives a disconnect. No worker or connection is retained.
type fileReview struct {
	target, note string
	unfinished   int
	others       []uvft.PendingUpload
	recoveries   []session.Recovery
}

func uploadNote(part uvft.PendingUpload, unknown bool) string {
	if unknown {
		return "上传改名结果待确认，请核对后再操作。\n目标 " + part.Remote + "\n临时文件 " + part.Temporary
	}
	return "上传未完成，目标 " + part.Remote + "\n可能残留临时文件 " + part.Temporary
}

func (r *fileReview) message() string {
	if r == nil {
		return ""
	}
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
	open, pinned, busy, editing        *core.Signal[bool]
	dir, draft, child, problem, action *core.Signal[string]
	entries                            *core.Signal[[]uvft.Entry]
	selected                           map[string]uvft.Entry
	selection, revision, unsupported   *core.Signal[int]
	tasks                              []*session.Task
	firstPending                       int
	details                            *core.Signal[*session.Task]
	limits                             *core.Signal[transferLimits]
	listed                             bool
	refreshDir                         string
}

func newPanel(cx *core.Scope, s *session.Session, blur func(), limits *core.Signal[transferLimits]) *filePanel {
	l := limits.GetUntracked()
	s.SetTransferLimits(l.upload, l.download)
	p := &filePanel{cx: cx, blur: blur, ctx: cx.Context(), s: s, limits: limits,
		open: core.NewSignal(cx, false), pinned: core.NewSignal(cx, false),
		busy: core.NewSignal(cx, false), editing: core.NewSignal(cx, false), action: core.NewSignal(cx, ""),
		dir: core.NewSignal(cx, "/"), draft: core.NewSignal(cx, "/"), child: core.NewSignal(cx, ""), problem: core.NewSignal(cx, ""),
		entries: core.NewSignalFunc[[]uvft.Entry](cx, nil, nil), selected: make(map[string]uvft.Entry),
		selection: core.NewSignal(cx, 0), revision: core.NewSignal(cx, 0), unsupported: core.NewSignal(cx, 0),
		details: core.NewSignal[*session.Task](cx, nil),
	}
	// Coalesce a batch into one listing. Defer it while the panel is
	// hidden or a path, rename or deletion is still being edited.
	cx.Effect(func() {
		_ = p.revision.Get()
		if p.refreshDir == "" || p.firstPending < len(p.tasks) || !p.open.Get() || p.directoryLocked() || p.action.Get() != "" {
			return
		}
		dir := p.refreshDir
		p.refreshDir = ""
		if dir == p.dir.Get() && p.s.FilesAvailable() {
			p.readDirectory(dir, nil, true)
		}
	})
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

func (p *filePanel) changed() {
	// The session processes tasks in order. Advance once past each finished
	// item, keeping the toolbar update independent of the length of history.
	for p.firstPending < len(p.tasks) {
		st := p.tasks[p.firstPending].Status()
		if st.State == session.Running || st.State == session.Confirming || st.State == session.Queued {
			break
		}
		if st.Upload && st.State == session.Completed && path.Dir(st.Remote) == p.dir.Get() {
			p.refreshDir = p.dir.Get()
		}
		p.firstPending++
	}
	p.revision.Set(p.revision.Get() + 1)
}

func (p *filePanel) activity() string {
	_ = p.revision.Get()
	if p.review.target != "" {
		return "待核对"
	}
	if p.firstPending < len(p.tasks) {
		st := p.tasks[p.firstPending].Status()
		switch st.State {
		case session.Running:
			label := "下载中"
			if st.Upload {
				label = "上传中"
			}
			if st.Size > 0 {
				return fmt.Sprintf("%s %d%%", label, int(100*float64(st.Done)/float64(st.Size)))
			}
			return label
		case session.Queued, session.Confirming:
			return string(st.State)
		}
	}
	return ""
}

// A path draft and the directory behind the current rows may differ.
func (p *filePanel) directoryLocked() bool { return p.busy.Get() || p.editing.Get() }

// A narrow window temporarily overrides the pin without changing the preference.
func (p *filePanel) canPin() bool { return p.cx.Env().Window().Width >= 950 }

func (p *filePanel) toggle() {
	p.action.Set("")
	p.open.Set(!p.open.Get())
	if p.open.Get() && !p.listed && !p.directoryLocked() {
		p.load(p.dir.Get(), nil)
	}
}

func (p *filePanel) load(dir string, change func() error) {
	p.readDirectory(dir, change, false)
}

func (p *filePanel) readDirectory(dir string, change func() error, afterUpload bool) {
	if p.busy.Get() {
		return
	}
	pendingRefresh := dir == p.refreshDir && p.refreshDir != ""
	if pendingRefresh {
		p.refreshDir = ""
	}
	p.busy.Set(true)
	p.action.Set("")
	if !afterUpload {
		p.problem.Set("")
	}
	go func() {
		var err error
		if change != nil {
			err = change()
		}
		applied := afterUpload || change != nil && err == nil
		var entries []uvft.Entry
		var unsupported int
		if err == nil {
			entries, err = p.s.List(p.ctx, dir)
			total := len(entries)
			entries = slices.DeleteFunc(entries, func(e uvft.Entry) bool { return p.s.CheckFileName(e.Name) != nil })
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
				// A rejected edit skipped List. Put the deferred upload refresh
				// back through the normal batch, visibility and draft guards.
				// An attempted automatic refresh must never retry itself.
				if pendingRefresh && !applied {
					p.refreshDir = dir
					p.changed()
				}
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
			if afterUpload && len(p.selected) > 0 {
				// Keep only entries that still have the same name, type and size.
				kept := make(map[string]uvft.Entry)
				for _, e := range entries {
					if old, ok := p.selected[e.Name]; ok && old == e {
						kept[e.Name] = e
					}
				}
				p.selected = kept
			} else {
				clear(p.selected)
			}
			p.selection.Set(len(p.selected))
		})
	}()
}

func (p *filePanel) enqueue(f session.File) {
	p.tasks = append(p.tasks, p.s.Enqueue(f))
	p.changed()
}

func (p *filePanel) cancel(t *session.Task) {
	if t.Cancel() {
		p.removeTask(t)
	}
}

func (p *filePanel) removeTask(t *session.Task) bool {
	i := slices.Index(p.tasks, t)
	if i < 0 {
		return false
	}
	p.tasks = slices.Delete(p.tasks, i, i+1)
	if i < p.firstPending {
		p.firstPending--
	}
	p.changed()
	return true
}

func (p *filePanel) queueUpload(dir, local string, size int64, folder bool) {
	f, err := p.uploadItem(dir, local, size, folder)
	if err != nil {
		p.problem.Set(fileError(err))
		return
	}
	p.enqueue(f)
}

func (p *filePanel) uploadItem(dir, local string, size int64, folder bool) (session.File, error) {
	name := filepath.Base(local)
	if err := p.s.CheckFileName(name); err != nil {
		return session.File{}, err
	}
	if err := uvft.CheckNewName(name); err != nil {
		return session.File{}, err
	}
	remote := path.Join(dir, name)
	if err := uvft.CheckPath(remote); err != nil {
		return session.File{}, err
	}
	return session.File{Upload: true, Dir: folder, Local: local, Remote: remote, Size: size}, nil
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
	// Enqueue in display order even when the user picked files out of order.
	files := make([]uvft.Entry, 0, len(p.selected))
	for _, e := range p.entries.Get() {
		if _, ok := p.selected[e.Name]; ok {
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

func (p *filePanel) uploadMenu(disabled func() bool) core.Node {
	warning := text("仅向没有其他写入者的目录上传，避免并发改名覆盖文件。", 12, muted)
	warning.Style.Width, warning.Style.Padding = core.Pt(176), core.Symmetric(6, 10)
	m := desktopMenu("upload", "上传", lucide.Upload(), p.blur,
		desktopMenuItem("upload-file", "上传文件…", p.upload),
		desktopMenuItem("upload-folder", "上传文件夹…", p.uploadFolder),
		warning)
	m.Trigger = core.Group{icon(lucide.Upload(), 16, ""), icon(lucide.ChevronDown(), 11, muted)}
	m.Style.Padding, m.Style.Gap = core.All(6), 3
	return core.Dynamic(func(*core.Scope) core.Node {
		// Menu has no Disabled property. Replace the trigger when locked
		// to close an open popup and prevent selection on a stale listing.
		if disabled() {
			return base.Button{TestID: m.TestID, Label: m.Label, Class: m.Class, Disabled: disabled,
				Children: []core.Node{m.Trigger}, Style: m.Style, Tooltip: m.Tooltip}
		}
		return m
	})
}

func (p *filePanel) controls(cx *core.Scope) core.Node {
	disabled := func() bool {
		_ = p.revision.Get()
		return p.directoryLocked() || !p.listed || !p.s.FilesAvailable()
	}
	noWrite := core.NewMemo(cx, func() bool { return disabled() || p.review.target != "" }).Get
	up := iconButton("up", "上一级", lucide.ArrowUp(), func() { p.load(path.Dir(p.dir.Get()), nil) })
	up.Disabled = func() bool { return disabled() || p.dir.Get() == "/" }
	refresh := iconButton("refresh", "刷新目录", lucide.RefreshCw(), func() { p.load(p.dir.Get(), nil) })
	refresh.Disabled = p.directoryLocked
	mkdir := iconButton("mkdir", "新建目录", lucide.FolderPlus(), func() {
		p.child.Set("")
		p.action.Set("create")
	})
	mkdir.Disabled = noWrite
	download := iconButton("download", "下载", lucide.Download(), p.download)
	download.Disabled = func() bool { return disabled() || p.selection.Get() == 0 }
	single := core.NewMemo(cx, func() uvft.Entry {
		if p.selection.Get() == 1 {
			for _, item := range p.selected {
				return item
			}
		}
		return uvft.Entry{}
	}).Get
	itemActions := core.Show{When: func() bool {
		return !noWrite() && single().Name != "" && p.action.Get() == ""
	}, Then: func(*core.Scope) core.Node {
		rename := iconButton("rename", "重命名", lucide.Pencil(), func() { p.child.Set(single().Name); p.action.Set("rename") })
		remove := iconButton("delete", "删除", lucide.Trash(), func() { p.action.Set("delete") })
		remove.Disabled = func() bool { return !p.s.CanDelete(single()) }
		remove.Class = "text-danger hover:bg-surface-hover"
		return core.Group{rename, remove}
	}}
	edit := core.Dynamic(func(*core.Scope) core.Node {
		if noWrite() {
			return nil
		}
		if p.action.Get() == "create" {
			return p.editName(uvft.Entry{})
		}
		if item := single(); item.Name != "" {
			return p.editItem(item)
		}
		return nil
	})
	actions := row(4, p.uploadMenu(noWrite), download, mkdir, p.limitControl(cx), core.View{Style: grow}, itemActions)
	actions.Style.Borders = core.Edges{Bottom: 1}
	actions.Class = "border-border"
	actions.Style.Padding = core.Edges{Bottom: 6}
	return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{row(4, up, p.location(), refresh), actions, edit}}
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
		confirm.Class = "text-danger hover:bg-surface-hover"
		cancel := button("cancel-edit", "取消", nil, func() { p.action.Set("") })
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			text("永久删除远端项目？仅可删除文件或空目录。\n"+remote, 13, danger), row(6, cancel, confirm),
		}}
	case "rename":
		return p.editName(item)
	}
	return nil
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
	confirm := primary(button(id, label, nil, submit))
	confirm.Style.Padding = core.Symmetric(6, 10)
	buttons := row(6, in, confirm, cancel)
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
			in.Style.Height = core.Pt(30)
			in.Style.FlexGrow = 1
			in.Style.FlexBasis = core.Pt(0)
			goTo := func() { p.load(p.draft.Get(), nil) }
			in.OnSubmit = func(string) { goTo() }
			goButton := iconButton("go", "前往", lucide.ArrowRight(), goTo)
			back := iconButton("back", "取消", lucide.X(), func() { p.editing.Set(false); p.problem.Set("") })
			in.Disabled, goButton.Disabled, back.Disabled = p.busy.Get, p.busy.Get, p.busy.Get
			editor := row(2, in, goButton, back)
			editor.Style.FlexGrow, editor.Style.FlexBasis = 1, core.Pt(0)
			return editor
		}
		dir := p.dir.Get()
		b := button("location", dir, lucide.FolderOpen(), func() {
			p.action.Set("")
			p.draft.Set(dir)
			p.editing.Set(true)
		})
		b.Disabled = p.busy.Get
		b.Style.Padding = core.Symmetric(6, 8)
		b.Class += " bg-inset"
		b.Style.FlexGrow, b.Style.FlexBasis = 1, core.Pt(0)
		b.Style.JustifyContent = core.JustifyStart
		b.Children[1] = core.Text{Class: "text-text", Content: dir, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), FontSize: 13}}
		b.Tooltip = text(dir, 13, ink)
		return b
	})
}

func (p *filePanel) entry(e uvft.Entry) core.Node {
	_ = p.selection.Get()
	_, on := p.selected[e.Name]
	check := icon(lucide.Square(), 16, muted)
	if on {
		check = icon(lucide.SquareCheck(), 16, teal)
	}
	selectItem := func() {
		p.action.Set("")
		if _, ok := p.selected[e.Name]; ok {
			delete(p.selected, e.Name)
		} else {
			p.selected[e.Name] = e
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
	b.Style.Padding = core.Symmetric(7, 6)
	if on {
		b.Class += " bg-secondary"
	}
	b.Tooltip = text(e.Name, 13, ink)
	label := core.Text{Class: "text-text", Content: e.Name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	if e.Dir {
		b.Children = []core.Node{icon(lucide.Folder(), 16, teal), label, icon(lucide.ChevronRight(), 15, muted)}
		pick := button("", "选择 "+e.Name, nil, selectItem)
		pick.Children = []core.Node{check}
		pick.Disabled = p.directoryLocked
		pick.Style.Padding = core.Symmetric(7, 6)
		b.Style.FlexGrow = 1
		b.Style.FlexBasis = core.Pt(0)
		return row(0, pick, b)
	}
	b.Children = []core.Node{check, icon(lucide.File(), 15, muted), label, core.Text{Content: byteSize(e.Size), Style: metricType, Class: muted}}
	return b
}

func (p *filePanel) view(cx *core.Scope) core.Node {
	title := core.Text{Class: "text-text", Content: "远端文件", Style: sectionType.Merge(core.Style{FlexGrow: 1})}
	pin := core.Show{When: p.canPin, Then: func(*core.Scope) core.Node {
		b := iconButton("pin-files", "", lucide.Pin(), func() {
			p.blur()
			p.pinned.Set(!p.pinned.Get())
		})
		b.Selected = p.pinned.Get
		b.Class += " selected:bg-secondary selected:text-accent"
		b.LabelFunc = func() string {
			if p.pinned.Get() {
				return "取消固定"
			}
			return "固定到右侧"
		}
		b.Tooltip = core.Text{Class: ink, ContentFunc: b.LabelFunc, Style: core.Style{FontSize: 12}}
		return b
	}}
	closePanel := iconButton("close-files", "收起文件面板", lucide.X(), p.toggle)
	count := core.Text{Class: "text-text-muted", TestID: "count", Style: core.Style{FontSize: 12}, ContentFunc: func() string {
		if p.busy.Get() {
			return "正在读取…"
		}
		if n := p.selection.Get(); n > 0 {
			return fmt.Sprintf("%d 项 · 已选 %d", len(p.entries.Get()), n)
		}
		return fmt.Sprintf("%d 项", len(p.entries.Get()))
	}}
	errorView := core.Show{When: func() bool { return p.problem.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.Text{Class: "text-danger", TestID: "file-error", ContentFunc: p.problem.Get, Style: core.Style{FontSize: 12}}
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
		case p.s.DownloadPending():
			return text("独立下载连接中，下载任务将稍后开始", 12, muted)
		case p.s.DownloadFallback():
			return text("独立下载不可用，后续下载使用桌面连接", 12, muted)
		}
		return nil
	})
	list := core.Dynamic(func(*core.Scope) core.Node {
		entries := p.entries.Get()
		empty := core.Show{When: func() bool { return !p.busy.Get() && p.listed && p.problem.Get() == "" && p.unsupported.Get() == 0 }, Then: func(*core.Scope) core.Node {
			return core.View{Style: core.Style{Padding: core.All(16), AlignItems: core.AlignCenter}, Children: []core.Node{text("此目录为空", 13, muted)}}
		}}
		return core.List{Style: grow, Empty: empty, Count: func() int { return len(entries) }, EstimatedSize: 31, MaxCells: 40,
			Row: func(_ *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(*core.Scope) core.Node { return p.entry(entries[r.Index()]) })
			}}
	})
	tasks := core.Show{When: func() bool {
		_ = p.revision.Get()
		return len(p.tasks) > 0 || p.review.target != ""
	}, Then: p.taskView}
	panel := core.View{TestID: "panel", Class: glassSurface, OnMouseDown: func(core.MouseButtonEvent) { p.blur() },
		Style: core.Style{Width: core.Pt(308), Height: core.Pct(100), FlexShrink: core.NoShrink, Padding: core.All(12), Gap: 8,
			Borders: core.Edges{Left: 1}, BackdropFilters: []core.Filter{core.Blur(18)}}}
	drop := p.dropTarget(cx, &panel)
	panel.Children = []core.Node{row(4, title, count, pin, closePanel), p.controls(cx), fallback, errorView, unsupported, list, drop, tasks}
	return panel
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

type taskRate struct {
	task *session.Task
	done int64
	text string
}

// The queue runs one transfer at a time. Watch its identity so progress
// updates and recycled list rows don't restart the sampling interval.
func (p *filePanel) transferRate(cx *core.Scope) *core.Signal[taskRate] {
	rate := core.NewSignal(cx, taskRate{})
	core.Watch(cx, func() *session.Task {
		_ = p.revision.Get()
		if p.details.Get() == nil && p.firstPending < len(p.tasks) {
			if t := p.tasks[p.firstPending]; t.Status().State == session.Running {
				return t
			}
		}
		return nil
	}, func(t *session.Task) {
		rate.Set(taskRate{})
		if t == nil {
			return
		}
		at, done := cx.Now(), t.Status().Done
		var tick func()
		tick = func() {
			now, st := cx.Now(), t.Status()
			elapsed := now.Sub(at).Seconds()
			if st.State == session.Running && elapsed > 0 && st.Done >= done {
				rate.Set(taskRate{t, st.Done, formatRate(float64(st.Done-done) / elapsed)})
			} else {
				rate.Set(taskRate{})
			}
			at, done = now, st.Done
			cx.AfterFunc(time.Second, tick)
		}
		cx.AfterFunc(time.Second, tick)
	})
	return rate
}

func (p *filePanel) taskView(cx *core.Scope) core.Node {
	rate := p.transferRate(cx)
	restart := core.NewSignal[*session.Task](cx, nil)
	title := core.Text{Class: "text-text", TestID: "tasks", Style: sectionType,
		ContentFunc: func() string {
			_ = p.revision.Get()
			if len(p.tasks) == 0 {
				return "操作待核对"
			}
			return fmt.Sprintf("传输任务  %d", len(p.tasks))
		}}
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
					return p.taskRow(p.tasks[len(p.tasks)-1-i], rate, restart.Set)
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
	return core.View{Class: "border-border", StyleFunc: func() core.Style {
		_ = p.revision.Get()
		height := core.Pct(32)
		if p.review.target != "" || p.details.Get() != nil {
			height = core.Pct(46)
		}
		return core.Style{Gap: 8, Height: height, Borders: core.Edges{Top: 1}, Padding: core.Edges{Top: 10}}
	}, Children: []core.Node{content, p.restartDownload(restart)}}
}

func (p *filePanel) taskRow(t *session.Task, rate *core.Signal[taskRate], restart func(*session.Task)) core.Node {
	st := t.Status()
	direction := "下载"
	if st.Upload {
		direction = "上传"
	}
	if st.Dir {
		direction += "文件夹"
	}
	filename := filepath.Base(t.Destination())
	if st.Upload {
		filename = path.Base(t.Destination())
	}
	name := direction + " · " + filename
	label := core.Text{Class: "text-text", Content: name, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: core.Style{FontSize: 13, FlexGrow: 1, FlexBasis: core.Pt(0)}}
	statusColor := teal
	switch st.State {
	case session.Queued, session.Skipped, session.Canceled:
		statusColor = muted
	case session.Failed, session.Unknown, session.Paused:
		statusColor = danger
	}
	top := row(6, label, text(string(st.State), 12, statusColor))
	var action base.Button
	switch {
	case st.State == session.Queued:
		action = iconButton("", "取消排队", lucide.X(), func() { p.cancel(t) })
	case st.CanCancel:
		action = iconButton("", "取消", lucide.X(), func() { p.cancel(t) })
	case st.Interrupted && !st.Upload && p.s.FilesAvailable():
		action = iconButton("", "恢复下载", lucide.RotateCw(), func() { p.blur(); restart(t) })
		action.Disabled = p.directoryLocked
	case (st.State == session.Failed || st.State == session.Canceled) && !st.FolderCreated && p.s.FilesAvailable() && (!st.Upload || p.review.target == ""):
		action = iconButton("", "重试", lucide.RotateCw(), func() { p.enqueue(st.File) })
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
	bar := core.View{Class: "bg-inset", Style: core.Style{Height: core.Pt(4), CornerRadius: 2}, Children: []core.Node{
		core.View{Class: "bg-accent", Style: core.Style{Height: core.Pt(4), Width: core.Pct(float32(ratio)), CornerRadius: 2}},
	}}
	total, ignored := byteSize(st.Size), ""
	if st.Ignored > 0 {
		ignored = fmt.Sprintf(" · 已略过 %d 个隐藏项、链接或特殊文件", st.Ignored)
	}
	detail := core.Text{Class: muted, Style: metricType, ContentFunc: func() string {
		done, speed := st.Done, ""
		if st.State == session.Running {
			if sample := rate.Get(); sample.task == t {
				done, speed = max(done, sample.done), " · "+sample.text
			}
		}
		return byteSize(done) + " / " + total + speed + ignored
	}}
	nodes := []core.Node{top, bar, detail}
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
