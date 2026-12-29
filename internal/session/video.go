package session

import (
	"errors"
	"image"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

// Allow the initial refresh plus two follow-ups for in-flight JPEG and
// CopyRect. Servers can ignore quality hints, so changing JPEG areas must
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
	lossy, covered                      image.Rectangle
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

// Called under Session.mu after each complete pixel update. A JPEG or
// CopyRect already in flight can land after SetEncodings. Wake the writer
// even in push mode if the outstanding repair doesn't cover those pixels.
func (s *Session) notePixels(r image.Rectangle, rects []image.Rectangle) {
	v := &s.video
	if !v.region.Empty() {
		r = r.Intersect(v.region)
		if !v.regionDeadline.IsZero() {
			for _, rect := range rects {
				if rect.Overlaps(v.region) {
					v.regionDeadline = time.Time{}
					break
				}
			}
		}
	}
	v.lossy = r
	if v.repairsLeft > 0 {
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
		v.lossy, v.covered = image.Rectangle{}, image.Rectangle{}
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
	if v.desired != v.sent {
		b.change = true
		// Removing JPEG hints does not make an active H.264 encoder lossless.
		if v.desired.JPEG >= 0 || s.conn.PreferredEncoding(v.desired) == video.H264 {
			v.repairsLeft = 0
		} else if v.sent.JPEG >= 0 || s.conn.PreferredEncoding(v.sent) == video.H264 {
			v.repairsLeft = maxLosslessRepairs
			v.covered = image.Rectangle{}
		}
		v.sent = v.desired
	}
	// A JPEG hint alone doesn't require a refresh. Only request regions
	// still affected by JPEG, once per outstanding area. Manual refresh
	// and resize requests take precedence and also cover these pixels.
	if v.repairsLeft > 0 && v.ready && !v.lossy.In(v.covered) {
		if !s.wantFull {
			b.repair = v.lossy
			v.repairsLeft--
		}
		v.covered = v.lossy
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
	KasmVNC bool
	rfb.FrameStats
	Region                                        image.Rectangle
	RegionFallback                                bool
	Preferred                                     string
	Started, Pending, Combined                    uint64
	PendingJPEG                                   int
	Continuous, SupportsContinuous, SupportsFence bool
	CanPush                                       bool
	HasFenceRTT                                   bool
	FenceRTT, Interval                            time.Duration
}

func (s *Session) VideoStatus() VideoStatus {
	status := VideoStatus{FrameStats: s.conn.FrameStats(), KasmVNC: s.conn.Negotiated().KasmVNC}
	status.Preferred = s.conn.PreferredEncoding(status.Requested).String()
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
