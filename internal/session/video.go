package session

import (
	"errors"
	"image"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Allow the initial refresh plus two follow-ups for in-flight pixels and
// CopyRect. Servers can ignore quality hints, so changing lossy areas must
// never trigger an endless stream of non-incremental requests.
const maxLosslessRepairs = 3

// A non-incremental request must return pixels even on an idle desktop.
// Do not leave the viewer frozen if a peer ignores subrectangle requests.
const regionRefreshTimeout = 5 * time.Second

// Protected by Session.mu. Only the serialized desktop writer changes the
// subscription and sends update requests. It never blocks the frame reader.
type videoControl struct {
	desired, sent                       display.Quality
	ready, resized                      bool
	allowPush, active, waitEnd, stopped bool
	replies                             []rfb.FenceRequestEvent
	nextProbe                           time.Time
	lossy, lossyImages, covered         image.Rectangle
	repairsLeft                         int
	selected                            *rfb.Screen
	region                              image.Rectangle
	regionDeadline                      time.Time
	regionFailed                        bool
}

type videoBatch struct {
	replies                      []rfb.FenceRequestEvent
	probe, subscribe, on, change bool
	quality                      display.Quality
	region, repair               image.Rectangle
}

// SetVideoRegion selects an advertised ExtendedDesktopSize screen. Empty or
// stale geometry restores the desktop. Keep the ID so a move or resize can be
// handled before the UI has consumed the new layout.
func (s *Session) SetVideoRegion(r image.Rectangle) {
	if s.conn != nil && s.conn.Negotiated().AppleHighPerformance() {
		return // SRTP always carries the entire canvas. Only the viewport changes.
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &s.video
	var selected *rfb.Screen
	if !v.regionFailed && len(s.screens) > 1 {
		for i := range s.screens {
			if s.screens[i].Rect == r {
				selected = &s.screens[i]
				break
			}
		}
	}
	if v.selected != nil && selected != nil && v.selected.ID == selected.ID {
		return
	}
	if v.selected != selected {
		v.selected = selected
		s.wakeWriter()
	}
}

func (s *Session) allowCopyRect(dst, src image.Rectangle) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.video.region
	// Only the source of the visible part must be current. In particular,
	// a late update for the old monitor need not cancel a new subscription.
	if !r.Empty() && !dst.Intersect(r).Add(src.Min.Sub(dst.Min)).In(r) {
		s.video.regionFailed, s.video.selected = true, nil
		s.wakeWriter()
		return false
	}
	return true
}

// SetVideoPolicy coalesces rapid menu and controller changes. No login,
// connection restart, or pixel format change is needed.
func (s *Session) SetVideoPolicy(q display.Quality, allowPush bool) {
	if s.conn.Negotiated().AppleHighPerformance() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.video.desired != q || s.video.allowPush != allowPush {
		s.video.desired, s.video.allowPush = q, allowPush
		s.wakeWriter()
	}
}

// A normal increment can be scheduled as soon as the first pixel header
// arrives. A resize always forces a complete refresh for the new dimensions.
func (s *Session) queueFrame(resized bool) {
	w, h := s.conn.Size()
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &s.video
	v.ready = w > 0 && h > 0
	if resized {
		v.resized = true
	}
	if !v.active || resized {
		s.wantUpdate = true
		s.wakeWriter()
	} else if !v.nextProbe.IsZero() && !time.Now().Before(v.nextProbe) {
		s.wakeWriter()
	}
}

// H.264 is a preference. A peer can still send JPEG or lossy WebP, even
// alongside video. Removing JPEG hints can only restore the image pixels
// while the client continues to request video.
func (v *videoControl) repairArea() image.Rectangle {
	if v.sent.Preferred == video.H264 {
		return v.lossyImages
	}
	return v.lossy
}

// Called under Session.mu after each complete pixel update. A lossy image or
// CopyRect already in flight can land after SetEncodings. Wake the writer
// even in push mode if the outstanding repair doesn't cover those pixels.
func (s *Session) notePixels(update rfb.UpdateEvent) {
	v := &s.video
	v.lossy, v.lossyImages = update.Lossy, update.LossyImages
	if !v.region.Empty() {
		v.lossy = v.lossy.Intersect(v.region)
		v.lossyImages = v.lossyImages.Intersect(v.region)
		if !v.regionDeadline.IsZero() {
			for _, rect := range update.Rects {
				if rect.Overlaps(v.region) {
					v.regionDeadline = time.Time{}
					break
				}
			}
		}
	}
	if v.repairsLeft > 0 {
		r := v.repairArea()
		v.covered = v.covered.Intersect(r)
		if !r.In(v.covered) {
			s.wakeWriter()
		}
	}
}

func (s *Session) queueFence(e rfb.FenceRequestEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Bound the backlog even if an upload is blocking the writer.
	if len(s.video.replies) >= 128 {
		return errors.New("rfb: too many pending Fence requests")
	}
	s.video.replies = append(s.video.replies, e)
	s.wakeWriter()
	return nil
}

func (s *Session) continuousEnded() {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &s.video
	if v.waitEnd {
		v.waitEnd = false
	} else if v.active {
		// Server ended the subscription on its own. Stay in pull mode
		// for this connection instead of repeatedly asking it to resume.
		v.active, v.stopped = false, true
		s.wantUpdate = true
	}
	s.wakeWriter()
}

// Called with mu and dispatch held. Record transitions before writing because
// the reader can receive a server acknowledgement before Write returns.
func (s *Session) planVideo() videoBatch {
	v := &s.video
	b := videoBatch{replies: v.replies, quality: v.desired}
	// A controller sample taken before a decoder failure can arrive after
	// the full refresh. Never re-advertise video on this connection.
	if b.quality.Preferred == video.H264 && s.conn.H264Disabled() {
		b.quality.Preferred = video.Default
	}
	v.replies = nil
	if v.selected != nil {
		b.region = s.conn.ScreenRegion(v.selected.ID)
		if !v.regionDeadline.IsZero() && !time.Now().Before(v.regionDeadline) && v.region == b.region && !v.resized {
			// Keep the local crop but stop asking this peer for subregions.
			v.regionFailed = true
			b.region = image.Rectangle{}
		}
		if b.region.Empty() {
			v.selected = nil
		}
	}
	if v.region != b.region || v.resized {
		// The old incremental base may be stale anywhere outside the
		// previous screen. Replace the subscription and seed it once.
		v.region = b.region
		v.resized = true
		s.wantUpdate, s.wantFull = true, true
		v.lossy, v.lossyImages, v.covered = image.Rectangle{}, image.Rectangle{}, image.Rectangle{}
		v.regionDeadline = time.Time{}
		if !v.region.Empty() {
			v.regionDeadline = time.Now().Add(regionRefreshTimeout)
		}
	}
	cu, fence := s.conn.UpdateSupport()
	if fence && !time.Now().Before(v.nextProbe) {
		b.probe = true
		v.nextProbe = time.Now().Add(5 * time.Second)
	}
	// A saved AVC preference may have been suppressed at startup. Retry
	// only if the new canvas fits, before requesting its first full frame.
	resume := v.resized && s.conn.H264Deferred(b.quality) && s.conn.PreferredEncoding(b.quality) == video.H264
	if b.quality != v.sent || resume {
		b.change = true
		leavingVideo := b.quality.Preferred != video.H264 && s.conn.PreferredEncoding(v.sent) == video.H264
		if b.quality.JPEG >= 0 {
			v.repairsLeft = 0
		} else if v.sent.JPEG >= 0 || leavingVideo {
			v.repairsLeft = maxLosslessRepairs
			v.covered = image.Rectangle{}
		}
		v.sent = b.quality
	}
	// Only request remaining lossy pixels once per outstanding area.
	// Manual refresh and resize requests also cover these pixels.
	if r := v.repairArea(); v.repairsLeft > 0 && v.ready && !r.In(v.covered) {
		if !s.wantFull {
			b.repair = r
			v.repairsLeft--
		}
		v.covered = r
	}
	b.on = cu && v.allowPush && v.ready && !v.waitEnd && !v.stopped
	b.subscribe = b.on != v.active || b.on && v.resized
	v.resized = false
	if v.active && !b.on {
		v.waitEnd = true
		s.wantUpdate = true
	}
	v.active = b.on
	if b.on && !s.wantFull {
		s.wantUpdate = false
	}
	return b
}

func (b videoBatch) send(c *rfb.Conn) error {
	for _, reply := range b.replies {
		if err := c.ReplyFence(reply); err != nil {
			return err
		}
	}
	if b.change {
		if err := c.SetEncodingQuality(b.quality); err != nil {
			return err
		}
	}
	if b.subscribe {
		if err := c.SetContinuousRegion(b.on, b.region); err != nil {
			return err
		}
	}
	if b.probe {
		return c.ProbeFence()
	}
	return nil
}

type VideoStatus struct {
	Media                               rfb.MediaStatus
	KasmVNC                             bool
	AppleHighPerformance, AppleFallback bool
	AudioPackets                        uint64
	AudioUnavailable                    bool
	rfb.FrameStats
	Region                                        image.Rectangle
	RegionFallback                                bool
	Preferred                                     string
	Started, Pending, Combined                    uint64
	PendingJPEG                                   int
	Continuous, SupportsContinuous, SupportsFence bool
	CanPush                                       bool
	H264Supported, H264Known, H264Disabled        bool
	HasFenceRTT                                   bool
	FenceRTT, Interval                            time.Duration
}

// CanTryH264 allows a bounded trial on peers that do not publish a list.
// The server may encode the whole desktop even for a small dirty region.
func (v VideoStatus) CanTryH264(size image.Point) bool {
	return !v.AppleHighPerformance && !v.H264Disabled && (!v.H264Known || v.H264Supported) && h264.ValidSize(size.X, size.Y) && h264.Available()
}

func (s *Session) VideoStatus() VideoStatus {
	status := VideoStatus{FrameStats: s.conn.FrameStats(), KasmVNC: s.conn.Negotiated().KasmVNC}
	status.H264Supported, status.H264Known = s.conn.H264Support()
	status.H264Disabled = s.conn.H264Disabled()
	if s.conn.H264Deferred(status.Requested) {
		status.Requested.Preferred = video.Default
	}
	status.AppleHighPerformance = s.conn.Negotiated().AppleHighPerformance()
	status.AppleFallback = s.appleFallback
	status.Preferred = s.conn.PreferredEncoding(status.Requested).String()
	if status.AppleHighPerformance {
		status.Media = s.conn.MediaStatus()
		status.AudioPackets = s.conn.AppleAudioPackets()
		status.AudioUnavailable = s.conn.AppleAudioUnavailable()
		status.Preferred = "HEVC"
	}
	status.Started = s.conn.UpdatesStarted()
	status.PendingJPEG = s.conn.PendingJPEG()
	status.SupportsContinuous, status.SupportsFence = s.conn.UpdateSupport()
	status.FenceRTT, status.HasFenceRTT = s.conn.FenceRTT()
	s.mu.Lock()
	status.Pending, status.Combined = s.pendingCost.Updates, s.combinedUpdates
	status.Region, status.RegionFallback = s.video.region, s.video.regionFailed
	status.Continuous, status.Interval = s.video.active, s.frameInterval
	status.CanPush = status.SupportsContinuous && !s.video.stopped && !s.video.waitEnd
	s.mu.Unlock()
	return status
}

// SetPlayback changes only local presentation, preserving the RFB quality
// controller and the remote screen subscription.
func (s *Session) SetPlayback(p video.Playback) {
	s.conn.SetPlayback(p)
}
