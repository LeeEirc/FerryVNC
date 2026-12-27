package session

import (
	"errors"
	"image"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

// Allow the initial refresh plus two follow-ups for in-flight JPEG and
// CopyRect. Servers can ignore quality hints, so changing JPEG areas must
// never trigger an endless stream of non-incremental requests.
const maxLosslessRepairs = 3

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
}

type videoBatch struct {
	replies                      []rfb.FenceRequestEvent
	probe, subscribe, on, change bool
	quality                      display.Quality
	repair                       image.Rectangle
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
		v.lossy, v.covered = image.Rectangle{}, image.Rectangle{}
		s.wantFull = true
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
func (s *Session) noteLossy(r image.Rectangle) {
	v := &s.video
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
	cu, fence := s.conn.UpdateSupport()
	if fence && !time.Now().Before(v.nextProbe) {
		b.probe = true
		v.nextProbe = time.Now().Add(5 * time.Second)
	}
	if v.desired != v.sent {
		b.change = true
		if v.desired.JPEG >= 0 {
			v.repairsLeft = 0
		} else if v.sent.JPEG >= 0 {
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
		if err := c.SetEncodingQuality(rfb.EncodingQuality(b.quality)); err != nil {
			return err
		}
	}
	if b.subscribe {
		if err := c.SetContinuousUpdates(b.on); err != nil {
			return err
		}
	}
	if b.probe {
		return c.ProbeFence()
	}
	return nil
}

type VideoStatus struct {
	rfb.FrameStats
	Started, Pending, Combined                    uint64
	PendingJPEG                                   int
	Continuous, SupportsContinuous, SupportsFence bool
	CanPush                                       bool
	HasFenceRTT                                   bool
	FenceRTT, Interval                            time.Duration
}

func (s *Session) VideoStatus() VideoStatus {
	status := VideoStatus{FrameStats: s.conn.FrameStats()}
	status.Started = s.conn.UpdatesStarted()
	status.PendingJPEG = s.conn.PendingJPEG()
	status.SupportsContinuous, status.SupportsFence = s.conn.UpdateSupport()
	status.FenceRTT, status.HasFenceRTT = s.conn.FenceRTT()
	s.mu.Lock()
	status.Pending, status.Combined = s.pendingCost.Updates, s.combinedUpdates
	status.Continuous, status.Interval = s.video.active, s.frameInterval
	status.CanPush = status.SupportsContinuous && !s.video.stopped && !s.video.waitEnd
	s.mu.Unlock()
	return status
}
