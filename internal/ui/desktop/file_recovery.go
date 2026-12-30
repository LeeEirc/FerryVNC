package desktop

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// A second window can see the same interruption. Publish a new snapshot
// for every choice, so a stale dialog cannot consume or enqueue it twice.
func (v *viewer) recoveryView(key app.Profile, p *filePanel, review *fileReview) (core.Node, func()) {
	cx := p.cx
	waiting := core.NewSignal(cx, review.target != "")
	open := core.NewSignal(cx, false)
	items := core.NewSignalFunc(cx, review.recoveries, nil)
	stale := core.NewSignal(cx, false)
	replace := func(next []session.Recovery) bool {
		if v.reviews[key] != review {
			open.Set(false)
			stale.Set(true)
			return false
		}
		if len(next) == 0 {
			delete(v.reviews, key)
			open.Set(false)
		} else {
			review = &fileReview{unfinished: len(next), recoveries: next}
			v.reviews[key] = review
		}
		items.Set(next)
		return true
	}
	acknowledge := func() {
		replace(items.Get())
		waiting.Set(false)
	}
	reminder := core.Dynamic(func(cx *core.Scope) core.Node {
		if stale.Get() {
			return fileReminder(cx, "其他窗口已更新恢复记录，请在该窗口查看。", p.blur, nil)
		}
		if waiting.Get() || len(items.Get()) == 0 {
			return nil
		}
		return fileReminder(cx, review.message(), func() { p.blur(); replace(nil) }, func() { p.blur(); open.Set(true) })
	})
	dialog := core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		index := core.NewSignal(cx, 0)
		dismiss := func() { open.Set(false) }
		content := core.Dynamic(func(cx *core.Scope) core.Node {
			list := items.Get()
			if len(list) == 0 {
				return nil
			}
			i := min(index.Get(), len(list)-1)
			consume := func(f *session.File) {
				// Ignore an event from an already replaced row.
				if current := items.GetUntracked(); len(current) != len(list) || &current[i] != &list[i] || !open.GetUntracked() {
					return
				}
				next := slices.Delete(slices.Clone(list), i, i+1)
				if !replace(next) {
					return
				}
				index.Set(min(i, max(0, len(next)-1)))
				if f != nil {
					// Do not open the file channel before explicit approval. A
					// newly opened panel can refresh after the batch completes.
					if !p.listed && !p.directoryLocked() {
						p.dir.Set(path.Dir(f.Remote))
						p.refreshDir = p.dir.Get()
					}
					p.open.Set(true)
					p.enqueue(*f)
				}
			}
			return p.recoveryItem(cx, list[i], i, len(list), index.Set, dismiss, consume)
		})
		return sessionDialog("recovery-dialog", "恢复任务", dismiss, content)
	}}
	return core.Group{reminder, dialog}, acknowledge
}

// After an auxiliary disconnect the desktop can still transfer files. Use
// the same destination checks as a reconnect, including partial folders.
func (p *filePanel) restartDownload(selected *core.Signal[*session.Task]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		t := selected.Get()
		if t == nil {
			return nil
		}
		item, ok := t.Recovery()
		if !ok {
			return nil
		}
		dismiss := func() { selected.Set(nil) }
		consume := func(f *session.File) {
			if selected.GetUntracked() != t {
				return
			}
			dismiss()
			// Supersede this attempt so a later disconnect cannot offer
			// the same interrupted task again.
			if p.removeTask(t) && f != nil {
				p.enqueue(*f)
			}
		}
		return sessionDialog("recovery-dialog", "恢复任务", dismiss,
			p.recoveryItem(cx, item, 0, 1, nil, dismiss, consume))
	})
}

func recoveryTarget(item session.Recovery, name string) (session.File, error) {
	f := item.File
	if f.Upload {
		if err := uvft.CheckNewName(name); err != nil {
			return f, err
		}
		f.Remote = path.Join(path.Dir(f.Remote), name)
		if err := uvft.CheckPath(f.Remote); err != nil {
			return f, err
		}
	} else {
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return f, errors.New("请填写有效的本机文件名")
		}
		f.Local = filepath.Join(filepath.Dir(f.Local), name)
	}
	if item.PartialFolder && f.Local == item.Local && f.Remote == item.Remote {
		return f, errors.New("原文件夹已写入部分内容，请换用新名称")
	}
	return f, nil
}

func (p *filePanel) recoveryItem(cx *core.Scope, item session.Recovery, i, count int, selectItem func(int), dismiss func(), consume func(*session.File)) core.Node {
	name, direction := filepath.Base(item.Local), "下载"
	if item.Upload {
		name, direction = path.Base(item.Remote), "上传"
	}
	if item.Dir {
		direction += "文件夹"
	}
	if item.PartialFolder {
		name += " (2)"
	}
	draft := core.NewSignal(cx, name)
	dest := field("recovery-name", "目标名称", draft)
	dest.Label = "目标名称"
	dest.Invalid = func() bool { _, err := recoveryTarget(item, draft.Get()); return err != nil }
	title := row(6, text(direction, 14, ink), core.View{Style: grow}, text(fmt.Sprintf("已传 %s / %s", byteSize(item.Done), byteSize(item.Size)), 12, muted))
	if count > 1 {
		previous := iconButton("recovery-prev", "上一项", lucide.ChevronLeft(), func() { selectItem(i - 1) })
		next := iconButton("recovery-next", "下一项", lucide.ChevronRight(), func() { selectItem(i + 1) })
		previous.Disabled = func() bool { return i == 0 }
		next.Disabled = func() bool { return i+1 >= count }
		title.Children = append(title.Children, previous, text(fmt.Sprintf("%d / %d", i+1, count), 12, ink), next)
	}
	disabled := func() bool {
		_ = p.revision.Get()
		return dest.Invalid() || !p.s.FilesAvailable() || p.directoryLocked() || p.review.target != "" || p.action.Get() != ""
	}
	start := primary(button("restart-transfer", "重新传输", nil, func() {
		if disabled() {
			return
		}
		if f, err := recoveryTarget(item, draft.Get()); err == nil {
			consume(&f)
		}
	}))
	start.Disabled = disabled
	hint := core.Dynamic(func(*core.Scope) core.Node {
		if _, err := recoveryTarget(item, draft.Get()); err != nil {
			return text(err.Error(), 12, danger)
		}
		if item.PartialFolder {
			return text("将从头传到新文件夹，保留原目录和已完成的文件。", 12, muted)
		}
		if item.Upload {
			return text("从头上传，跳过同名项。请确认源文件内容和远端目录没有其他写入者。", 12, muted)
		}
		return text("将重新检查远端项目并从头下载，跳过本机同名项。", 12, muted)
	})
	source, target := "远端来源  "+item.Remote, "本机目标  "+filepath.Dir(item.Local)
	if item.Upload {
		source, target = "本机来源  "+item.Local, "远端目标  "+path.Dir(item.Remote)
	}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		title,
		core.View{Class: "bg-inset", Style: core.Style{CornerRadius: 8, Padding: core.All(10), Gap: 7}, Children: []core.Node{
			text(source, 13, ink), text(target, 13, ink),
		}},
		core.View{Style: core.Style{Gap: 6}, Children: []core.Node{text("目标名称", 12, muted), dest, hint}},
		row(6, button("remove-recovery", "移除此项", nil, func() { consume(nil) }), core.View{Style: grow},
			button("cancel-recovery", "稍后", nil, dismiss), start),
	}}
}
