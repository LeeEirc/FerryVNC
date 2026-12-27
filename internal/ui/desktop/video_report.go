package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/session"
	"github.com/nsgo-dev/nsgo/core"
)

// Sample once per summary tick while diagnostics are visible. Keep the
// actual encoding separate from the compression and JPEG preferences.
func (info sessionInfo) videoReport(metrics *core.Signal[sessionMetrics]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		status := core.NewMemo(cx, func() session.VideoStatus {
			metrics.Get()
			return info.files.s.VideoStatus()
		})
		encoding := infoRow("编码", core.Text{TestID: "frame-encoding", ContentFunc: func() string {
			primary, _ := status.Get().Encodings()
			if primary == "" {
				return "等待首帧"
			}
			return primary
		}})
		update := infoRow("更新", core.Text{TestID: "frame-update", ContentFunc: func() string {
			if status.Get().Continuous {
				return "连续推送"
			}
			return "增量请求"
		}})
		details := core.Text{TestID: "frame-report", Class: ink, Selectable: core.SelectableOn,
			Style: core.Style{FontSize: 12, LineHeight: 18, FontVariant: core.FontTabularNums},
			ContentFunc: func() string {
				return frameReport(status.Get(), metrics.Get().fps, *info.submitTime)
			}}
		return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
			encoding, update, detailDisclosure("video-details", "性能详情", details),
		}}
	})
}

func frameReport(status session.VideoStatus, fps string, submit time.Duration) string {
	_, others := status.Encodings()
	var lines []string
	if len(others) != 0 {
		lines = append(lines, "其他编码  "+strings.Join(others, "、"))
	}
	jpeg := "关闭"
	if status.Requested.JPEG >= 0 {
		jpeg = fmt.Sprintf("%d/9", status.Requested.JPEG)
	}
	lines = append(lines, fmt.Sprintf("请求  24 位 · 压缩 %d/9 · JPEG %s", status.Requested.Compression, jpeg))
	if !status.Continuous {
		push := "未确认"
		if status.SupportsContinuous {
			push = "已支持"
		}
		lines = append(lines, "连续推送  "+push)
	}
	fence := "未确认"
	if status.SupportsFence {
		fence = "已确认"
		if status.FenceRTT > 0 {
			fence += " · 往返 " + milliseconds(status.FenceRTT)
		}
	}
	lines = append(lines, "Fence  "+fence)
	rate := "帧率  " + fps
	if status.Interval > 0 {
		rate += fmt.Sprintf(" · 上限 %.0f FPS", float64(time.Second)/float64(status.Interval))
	}
	lines = append(lines, rate)
	if status.Bytes > 0 {
		lines = append(lines, "读取等待  "+milliseconds(status.Receive)+" · 解码合成  "+milliseconds(status.Decode))
		if submit > 0 {
			lines = append(lines, "渲染提交  "+milliseconds(submit))
		}
	}
	return strings.Join(lines, "\n")
}

func milliseconds(d time.Duration) string {
	if d > 0 && d < 100*time.Microsecond {
		return "<0.1 ms"
	}
	return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
}
