package session

import (
	"errors"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
)

// Protected by Session.mu. Only the serialized desktop writer changes the
// subscription and sends update requests. It never blocks the frame reader.
type videoControl struct {
	desired, sent                       display.Quality
	ready, resized                      bool
	allowPush, active, waitEnd, stopped bool
	replies                             []rfb.FenceRequestEvent
	nextProbe                           time.Time
}

type videoBatch struct {
	replies                      []rfb.FenceRequestEvent
	probe, subscribe, on, change bool
	quality                      display.Quality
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
		s.wantFull = true
	}
	if !v.active || resized {
		s.wantUpdate = true
		s.wakeWriter()
	} else if !v.nextProbe.IsZero() && !time.Now().Before(v.nextProbe) {
		s.wakeWriter()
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
		if v.ready && v.sent.JPEG >= 0 && v.desired.JPEG < 0 {
			// Repair static pixels that would otherwise stay lossy forever.
			s.wantUpdate, s.wantFull = true, true
		}
		v.sent = v.desired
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
	status.Pending, status.Combined = s.pendingUpdates, s.combinedUpdates
	status.Continuous, status.Interval = s.video.active, s.frameInterval
	s.mu.Unlock()
	return status
}
