package display

import (
	"errors"
	"strconv"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Preferences are user choices, not a snapshot of the adaptive controller.
// Zero values keep the original automatic behaviour and the mode's FPS limit.
type Preferences struct {
	Playback video.Playback `json:",omitzero"`
	Quality  Mode           `json:",omitempty"`
	MaxFPS   int            `json:",omitempty"`
	Encoding string         `json:",omitempty"`
}

var encodings = map[string]video.Codec{
	"": video.Default, "tight": video.Tight, "zrle": video.ZRLE, "raw": video.Raw, "h264": video.H264,
}

func (p Preferences) Validate() error {
	if p.Playback.Attenuation < 0 || p.Playback.Attenuation > 100 {
		return errors.New("音量须为 0 到 100 的整数")
	}
	switch p.Quality {
	case Auto, HighDefinition, Smooth, DataSaver:
	default:
		return errors.New("画质须为 auto、hd、smooth 或 saver")
	}
	if p.MaxFPS < 0 || p.MaxFPS > 60 {
		return errors.New("帧率上限须为 1 到 60 的整数，留空时跟随画面模式")
	}
	if _, ok := encodings[p.Encoding]; !ok {
		return errors.New("首选编码须为 auto、tight、zrle、raw 或 h264")
	}
	return nil
}

// ParseFPS keeps an invalid draft distinct from the default until Validate.
func ParseFPS(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || strconv.Itoa(n) != s {
		return -1
	}
	return n
}

func (p Preferences) FPS() int {
	if p.MaxFPS != 0 {
		return p.MaxFPS
	}
	return p.Quality.MaxFPS()
}

func (p Preferences) FrameRate() FrameRate {
	return FrameRate{mode: p.Quality, fps: p.FPS(), ceiling: p.FPS()}
}

// RFB continuous updates carry no rate limit. Use paced pulls for an
// explicit lower cap, even when the server supports pushing updates.
func (p Preferences) AllowPush(interval time.Duration) bool {
	return (p.MaxFPS == 0 || p.MaxFPS == 60) && interval < time.Second/15
}

func (p Preferences) Controller() QualityController {
	return QualityController{mode: p.Quality, preferred: encodings[p.Encoding]}
}

func (p Preferences) InitialQuality() Quality {
	q := p.Controller()
	return q.current()
}
