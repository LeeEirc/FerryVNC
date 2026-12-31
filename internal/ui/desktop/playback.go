package desktop

import (
	"strconv"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/video"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
)

// The slider controls one connection. Muting does not overwrite the chosen
// level, including when the default device changes during a session.
func audioControls(id string, read func() video.Playback, write func(video.Playback), disabled func() bool) core.Node {
	mute := checkbox(id+"-mute", "静音", func() bool { return read().Muted }, func(on bool) { p := read(); p.Muted = on; write(p) }, disabled)
	level := core.Text{TestID: id + "-level", Class: ink, Style: core.Style{Width: core.Pt(39), FontSize: 12}, ContentFunc: func() string { return strconv.Itoa(read().Volume()) + "%" }}
	slider := base.Slider{
		TestID: id + "-volume", ThumbTestID: id + "-volume-thumb", Label: "远端音量", Disabled: disabled,
		Value:          func() base.SliderValue { return base.SingleValue(float64(read().Volume())) },
		OnChange:       func(v base.SliderValue) { p := read(); p.Attenuation = 100 - int(v.End); write(p) },
		ValueText:      func(v float64) string { return strconv.Itoa(int(v)) + "%" },
		Style:          core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Height: core.Pt(28)},
		TrackStyle:     core.Style{Height: core.Pt(28)},
		IndicatorClass: "bg-inset", IndicatorStyle: core.Style{Height: core.Pt(5), CornerRadius: 3, Margin: core.Edges{Top: 12}},
		RangeClass: "bg-accent", RangeStyle: core.Style{CornerRadius: 3},
		ThumbClass: "bg-surface border-accent", ThumbStyle: core.Style{Width: core.Pt(16), Height: core.Pt(16), CornerRadius: 8, BorderWidth: 2, Margin: core.Edges{Top: 6}},
	}
	return row(9, text("远端音量", 13, ink), slider, level, mute)
}

func sessionAudioDialog(open *core.Signal[bool], prefs *core.Signal[display.Preferences]) core.Node {
	return core.Show{When: open.Get, Then: func(*core.Scope) core.Node {
		dismiss := func() { open.Set(false) }
		read := func() video.Playback { return prefs.Get().Playback }
		write := func(next video.Playback) { p := prefs.GetUntracked(); p.Playback = next; prefs.Set(p) }
		return sessionDialog("audio-dialog", "远端声音", dismiss,
			audioControls("session", read, write, nil),
			row(6, text("仅本次会话，实时生效", 12, muted), core.View{Style: grow}, primary(button("close-audio", "完成", nil, dismiss))))
	}}
}
