package desktop

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/nsgo-dev/nsgo/core"
)

// Sample once per summary tick while diagnostics are visible. Keep the
// actual encoding separate from the compression and JPEG preferences.
func (info sessionInfo) videoReport(cx *core.Scope, metrics *core.Signal[sessionMetrics]) core.Node {
	encoding := infoRow("编码", core.Text{TestID: "frame-encoding", ContentFunc: func() string {
		primary, _ := metrics.Get().video.Encodings()
		if primary == "" {
			return "等待首帧"
		}
		return primary
	}})
	update := infoRow("更新", core.Text{TestID: "frame-update", ContentFunc: func() string {
		if metrics.Get().video.AppleHighPerformance {
			return "SRTP 推送"
		}
		if metrics.Get().video.Continuous {
			return "连续推送"
		}
		return "增量请求"
	}})
	details := core.Text{TestID: "frame-report", Class: ink, Selectable: core.SelectableOn,
		Style: core.Style{FontSize: 12, LineHeight: 18, FontVariant: core.FontTabularNums},
		ContentFunc: func() string {
			m := metrics.Get()
			report := frameReport(m, info.presentation)
			if fps := info.prefs.Get().MaxFPS; fps > 0 {
				env := cx.Env()
				floor := backgroundInterval(env.Lifecycle(), env.Minimized(), env.WindowFocused())
				report = limitReport(fps, m.video.Interval, floor) + "\n" + report
			}
			return report
		}}
	return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
		encoding, update, detailDisclosure("video-details", "性能详情", details),
	}}
}

func limitReport(fps int, interval, floor time.Duration) string {
	label := fmt.Sprintf("设定上限  %d FPS", fps)
	if interval <= time.Second/time.Duration(fps) {
		return label
	}
	switch {
	case interval == floor && floor == time.Second/2:
		return label + " · 后台限帧"
	case interval == floor:
		return label + " · 窗口未聚焦"
	case floor == 0 && interval <= time.Second/15:
		return label + " · 自动调节中"
	}
	return label // The window state changed since the last sample.
}

func frameReport(m sessionMetrics, p *presentationStats) string {
	status := m.video
	primary, others := status.Encodings()
	videoDecoder := "FFmpeg"
	if status.VideoDecoder == "FFmpeg" {
		videoDecoder += " · 软件"
	} else if status.VideoDecoder != "" {
		videoDecoder += " · " + status.VideoDecoder + " 硬件"
	}
	var lines []string
	if status.AppleHighPerformance {
		media := status.Media
		audio := "未接收"
		playing := false
		switch {
		case media.Network.AudioStopped:
			audio = "音频接收已停止"
		case media.Network.AudioRetrying:
			audio = "音频接收重试中"
		case status.AudioUnavailable:
			audio = "本机音频不可用"
		case media.AudioNegotiated && status.AudioPackets > 0:
			audio = "AAC-ELD · 48 kHz 立体声"
			playing = !media.Playback.Muted && media.Playback.Volume() > 0
			if media.Playback.Muted {
				audio += " · 已静音"
			} else {
				audio += fmt.Sprintf(" · %d%%", media.Playback.Volume())
			}
		}
		if n := media.Network.AudioRetries; n > 0 {
			audio += fmt.Sprintf(" · 已重试 %d 次", n)
		}
		lines = append(lines, "HEVC 解码  "+videoDecoder, "声音  "+audio)
		if playing && media.Sync.Delay > 0 {
			clock := "RTP"
			if media.Sync.SenderClock {
				clock = "RTCP 发送时钟"
			}
			lines = append(lines, fmt.Sprintf("音画同步  %s · 目标缓冲 %d ms", clock, media.Sync.Delay.Milliseconds()))
		}
		if n := media.Network; n.VideoPackets > 0 {
			mode := ""
			if n.Degraded {
				mode = "弱网 · "
			}
			lines = append(lines, fmt.Sprintf("网络  %s抖动 %d ms · 补包等待 %d ms", mode, n.VideoJitter.Milliseconds(), n.RepairWindow.Milliseconds()))
			if n.VideoLost+n.VideoRecovered+n.VideoLate > 0 {
				lines = append(lines, fmt.Sprintf("视频包  丢失 %d · 补回 %d · 迟到 %d", n.VideoLost, n.VideoRecovered, n.VideoLate))
			}
		}
		if media.AudioDropped > 0 {
			lines = append(lines, fmt.Sprintf("丢弃音频包  %d", media.AudioDropped))
		}
		return deliveryReport(m, p, lines)
	}
	if status.AppleFallback {
		lines = append(lines, "Mac 高性能不可用，已回退标准 VNC")
	}
	if len(others) != 0 {
		lines = append(lines, "其他编码  "+strings.Join(others, "、"))
	}
	if status.JPEGDecoder != "" {
		decoder := "JPEG 解码  " + status.JPEGDecoder
		if status.JPEGWorkers > 1 {
			decoder += fmt.Sprintf(" · 峰值 %d 块", status.JPEGWorkers)
		}
		lines = append(lines, decoder)
	}
	if status.PendingJPEG != 0 {
		lines = append(lines, fmt.Sprintf("JPEG 处理中  %d 块", status.PendingJPEG))
	}
	quality := "无损"
	if status.Requested.JPEG >= 0 {
		quality = fmt.Sprintf("JPEG %d/9", status.Requested.JPEG)
		if status.Requested.Fine > 0 {
			quality += fmt.Sprintf(" · Q%d %s", status.Requested.Fine, status.Requested.Chroma)
		}
	}
	if status.KasmVNC {
		if status.Requested.JPEG < 0 {
			quality = "无损 · QOI"
		} else {
			quality = "WebP / " + quality
		}
	}
	if primary == video.H264.String() || slices.Contains(others, video.H264.String()) {
		lines = append(lines, "H.264 解码  "+videoDecoder)
	}
	request := "请求"
	if status.H264Disabled {
		lines = append(lines, "H.264  本次连接已切回常规编码，重新连接后可再试")
	} else if status.Requested.Preferred == video.H264 {
		if status.Preferred == video.H264.String() {
			request = "备用编码"
		} else {
			lines = append(lines, "H.264  本机 FFmpeg 解码库不可用，已回退")
		}
	}
	separator := " · "
	if status.Requested.Fine > 0 {
		separator = "\n"
	}
	lines = append(lines, fmt.Sprintf("%s  24 位 · 压缩 %d/9%s%s", request, status.Requested.Compression, separator, quality))
	if status.Preferred != "" && status.Preferred != strings.SplitN(primary, " ", 2)[0] {
		lines = append(lines, "首选编码  "+status.Preferred)
	}
	if status.RegionFallback {
		lines = append(lines, "更新范围  已回退全桌面")
	} else if !status.Region.Empty() {
		lines = append(lines, fmt.Sprintf("请求区域  %d × %d", status.Region.Dx(), status.Region.Dy()))
	}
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
		if status.HasFenceRTT {
			fence += " · 往返 " + milliseconds(status.FenceRTT)
		}
	}
	lines = append(lines, "Fence  "+fence, "延迟测量  优先使用 Fence，直连时缺少样本则使用 TCP")
	return deliveryReport(m, p, lines)
}

func deliveryReport(m sessionMetrics, p *presentationStats, lines []string) string {
	status := m.video
	if m.channels != "" {
		lines = append(lines, m.channels)
	}
	if m.rates != "" {
		lines = append(lines, m.rates)
	}
	rate := fmt.Sprintf("已合并 %d · 待提交 %d", status.Combined, status.Pending)
	if status.Interval > 0 {
		rate += fmt.Sprintf(" · 当前上限 %.0f FPS", float64(time.Second)/float64(status.Interval))
	}
	lines = append(lines, rate)
	if p95, p99 := p.percentiles(); p95 > 0 {
		lines = append(lines, "帧间隔  P95 "+milliseconds(p95)+" · P99 "+milliseconds(p99))
	}
	if status.Bytes > 0 {
		decode := "解码合成  " + milliseconds(status.Decode)
		if !status.AppleHighPerformance {
			decode = "读取等待  " + milliseconds(status.Receive) + " · " + decode
		}
		lines = append(lines, decode)
		if p.count > 0 {
			lines = append(lines, "渲染提交  "+milliseconds(p.submit)+" · 排队 "+milliseconds(p.wait))
		}
		// A slow sample indicates a stage to inspect, not the cause of a stall.
		if peak := max(status.Receive, status.Decode, p.submit); status.Interval > 0 && peak > status.Interval {
			stage := "画面转换与提交"
			switch peak {
			case status.Receive:
				stage = "数据读取"
			case status.Decode:
				stage = "解码与合成"
			default:
				if p.wait > p.submit/2 {
					stage = "界面排队"
				}
			}
			lines = append(lines, "最近耗时较高  "+stage)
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
