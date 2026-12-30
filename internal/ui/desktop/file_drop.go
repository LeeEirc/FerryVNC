package desktop

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func localDrop(raw string) (string, os.FileInfo, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Host != "" && !strings.EqualFold(u.Host, "localhost") || strings.HasPrefix(u.Path, "//") {
		return "", nil, errors.New("只能拖入本机文件或文件夹")
	}
	var local string
	if f, err := core.FileFromURL(raw); err == nil {
		local = f.Path
	} else if d, err := core.DirectoryFromURL(raw); err == nil {
		local = d.Path
	} else {
		return "", nil, errors.New("无法读取拖入的本机项目，请检查路径和权限")
	}
	local = filepath.Clean(local)
	if !filepath.IsAbs(local) || filepath.Dir(local) == local {
		return "", nil, errors.New("请选择本机的文件或子目录")
	}
	info, err := os.Lstat(local)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return "", nil, fmt.Errorf("不支持链接或特殊文件 %q", info.Name())
	}
	if !info.IsDir() && info.Size() > uvft.MaxSize {
		return "", nil, fmt.Errorf("文件 %q 超过 4,294,967,294 字节", info.Name())
	}
	return local, info, nil
}

// Check the whole selection off the UI thread before offering to transfer
// anything. The worker reopens each source and checks for name collisions.
func (p *filePanel) droppedItems(ctx context.Context, dir string, uris []string) ([]session.File, error) {
	files := make([]session.File, 0, len(uris))
	seen := make(map[string]bool)
	for i, raw := range uris {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		local, info, err := localDrop(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 项无法上传。%w", i+1, err)
		}
		size := info.Size()
		if info.IsDir() {
			size = 0
		}
		f, err := p.uploadItem(dir, local, size, info.IsDir())
		if err != nil {
			return nil, err
		}
		if seen[f.Remote] {
			return nil, fmt.Errorf("拖入的项目中有重名项 %q，请分开上传", info.Name())
		}
		seen[f.Remote] = true
		files = append(files, f)
	}
	return files, nil
}

func (p *filePanel) dropTarget(cx *core.Scope, panel *core.View) core.Node {
	hover := core.NewSignal(cx, "")
	checking := core.NewSignal(cx, false)
	pending := core.NewSignalFunc[[]session.File](cx, nil, nil)
	allowed := func() bool {
		_ = p.revision.Get()
		return p.open.Get() && !p.directoryLocked() && p.listed && p.review.target == "" && p.action.Get() == "" && p.s.FilesAvailable()
	}
	const unavailable = "请先打开可上传的远端目录，完成编辑或核对后再拖入。"
	panel.OnFileDragEnter = func() { hover.Set(p.dir.Get()) }
	panel.OnFileDragLeave = func() { hover.Set("") }
	panel.OnFileDrop = func(uris []string) {
		dir, entered := p.dir.Get(), hover.Get()
		hover.Set("")
		if len(uris) == 0 || checking.Get() || len(pending.Get()) != 0 {
			return
		}
		if !allowed() || entered != "" && entered != dir {
			p.problem.Set(unavailable)
			return
		}
		p.blur()
		p.problem.Set("")
		checking.Set(true)
		ctx := cx.Context()
		go func(input []string) {
			items, err := p.droppedItems(ctx, dir, input)
			cx.Post(func() {
				checking.Set(false)
				switch {
				case err != nil:
					p.problem.Set(fileError(err))
				case !allowed() || p.dir.Get() != dir:
					p.problem.Set(unavailable)
				default:
					pending.Set(items)
				}
			})
		}(slices.Clone(uris))
	}
	showHint := core.NewMemo(cx, allowed)
	hint := core.Dynamic(func(*core.Scope) core.Node {
		if !showHint.Get() {
			return nil
		}
		label, class := "拖入本机文件或文件夹上传", muted
		if checking.Get() {
			label = "正在检查拖入的项目…"
		} else if hover.Get() != "" {
			label, class = "松开以确认上传到当前目录", teal
		}
		r := row(6, icon(lucide.Upload(), 14, class), text(label, 12, class))
		r.Class = "bg-inset"
		if hover.Get() != "" {
			r.Class = "bg-secondary"
		}
		r.Style.JustifyContent, r.Style.CornerRadius, r.Style.Padding = core.JustifyCenter, 6, core.All(8)
		return r
	})
	confirm := core.Show{When: func() bool { return len(pending.Get()) > 0 }, Then: func(*core.Scope) core.Node {
		items := pending.GetUntracked()
		dir := path.Dir(items[0].Remote)
		dismiss := func() { pending.Set(nil) }
		start := func() {
			if len(pending.Get()) == 0 {
				return
			}
			dismiss()
			if !allowed() || p.dir.Get() != dir {
				p.problem.Set(unavailable)
				return
			}
			for _, f := range items {
				p.enqueue(f)
			}
		}
		list := core.List{Style: core.Style{Height: core.Pt(core.Points(30 * min(len(items), 5)))}, EstimatedSize: 30, MaxCells: 10,
			Count: func() int { return len(items) },
			Row: func(_ *core.Scope, r core.ListRow) core.Node {
				return core.Dynamic(func(*core.Scope) core.Node {
					f := items[r.Index()]
					symbol, size := lucide.File(), byteSize(f.Size)
					if f.Dir {
						symbol, size = lucide.Folder(), "文件夹"
					}
					name := text(filepath.Base(f.Local), 13, ink)
					name.MaxLines, name.EllipsizeMode, name.Style.FlexGrow, name.Style.FlexBasis = 1, core.EllipsizeMiddle, 1, core.Pt(0)
					item := row(7, icon(symbol, 15, teal), name, text(size, 12, muted))
					item.Style.Height = core.Pt(30)
					return item
				})
			}}
		return sessionDialog("drop-dialog", "确认上传", dismiss,
			text("远端目录  "+dir, 13, ink), list,
			text("同名项会跳过。请确认目录没有其他写入者，避免并发改名覆盖文件。文件夹内将略过隐藏项、链接及特殊文件。", 12, muted),
			row(6, text(fmt.Sprintf("共 %d 项", len(items)), 12, muted), core.View{Style: grow},
				button("cancel-drop", "取消", nil, dismiss), primary(button("confirm-drop", "上传", nil, start))))
	}}
	return core.Group{hint, confirm}
}
