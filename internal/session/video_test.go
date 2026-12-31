package session

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/display"
	"github.com/LeeEirc/FerryVNC/internal/h264"
	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/LeeEirc/FerryVNC/internal/uvft"
	"github.com/LeeEirc/FerryVNC/internal/video"
)

func videoPixel() []byte {
	return []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 11, 22, 33, 0}
}

func videoH264() []byte {
	red, _, _ := testpeer.H264Frames()
	frame := binary.BigEndian.AppendUint32([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 50}, uint32(len(red)))
	return append(binary.BigEndian.AppendUint32(frame, 1), red...)
}

func videoJPEG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	// One JPEG pixel at (1, 0) on the 2x2 desktop.
	msg := []byte{0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 7, 0x90}
	return append(binary.AppendUvarint(msg, uint64(data.Len())), data.Bytes()...)
}

// SetEncodings replaces the entire list. Keep negotiated extensions across
// changes and verify the actual compression and JPEG hints sent to the peer.
func (p peer) wantQuality(q display.Quality, ultra bool) {
	p.t.Helper()
	p.Want([]byte{2, 0})
	enc := make([]int32, binary.BigEndian.Uint16(p.ReadN(2)))
	if err := binary.Read(p, binary.BigEndian, enc); err != nil {
		p.t.Fatal(err)
	}
	for _, code := range []int32{7, 6, 16, 0, -223, -308, -312, -313} {
		if !slices.Contains(enc, code) {
			p.t.Fatalf("missing encoding %d in %v", code, enc)
		}
	}
	if q.Preferred == video.H264 {
		if (enc[0] == 50) != h264.Available() {
			p.t.Fatalf("unexpected H.264 preference in %v", enc)
		}
		q.Preferred = video.Default
	} else if slices.Contains(enc, 50) {
		p.t.Fatalf("unexpected H.264 advertisement in %v", enc)
	}
	got := display.Quality{Compression: -1, JPEG: -1}
	for _, code := range enc {
		switch {
		case code >= -256 && code <= -247:
			got.Compression = int(code) + 256
		case code >= -32 && code <= -23:
			got.JPEG = int(code) + 32
		case code >= -511 && code <= -412:
			got.Fine = int(code) + 512
		case code == -768:
			got.Chroma = "4:4:4"
		case code == -767:
			got.Chroma = "4:2:0"
		case code == -766:
			got.Chroma = "4:2:2"
		}
	}
	if got != q || slices.Contains(enc, -32763) != ultra {
		p.t.Fatalf("unexpected SetEncodings %v, want %+v with UltraVNC=%v", enc, q, ultra)
	}
}

func TestVideoRequestPipeline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := frameSession(t)
		// Hold back the first pixel of a two-rectangle update. The successor
		// request and keyboard input must already travel in the other direction.
		b := videoPixel()
		b[3] = 2
		p.Send(b[:16])
		p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		s.Key('q', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'q'})
		synctest.Wait()
		if len(s.Frames()) != 0 || s.VideoStatus().Bytes != 0 {
			t.Fatal("published an incomplete update")
		}
		time.Sleep(17 * time.Millisecond)
		// Finish with a CopyRect and read ahead into a Bell message.
		p.Send(append(b[16:], 0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 2))
		synctest.Wait()
		status := s.VideoStatus()
		main, others := status.Encodings()
		if len(s.Frames()) != 1 || status.Bytes != 36 || status.Receive != 17*time.Millisecond ||
			main != "Raw" || !slices.Equal(others, []string{"CopyRect"}) {
			t.Fatalf("unexpected frame stats %+v, encodings %q %v", status, main, others)
		}
		s.Key('q', false)
		p.Want([]byte{4, 0, 0, 0, 0, 0, 0, 'q'}) // No second request on completion.
	})
}

func TestVideoProfilePacesContinuousServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prefs := display.Preferences{Quality: display.Smooth, MaxFPS: 24, Encoding: "zrle"}
		s, p := modernSession(t, Options{Display: prefs}, 8, false, nil)
		p.Send([]byte{150})
		synctest.Wait()
		for i := 0; i < 4; i++ {
			start := time.Now()
			p.Send(videoPixel())
			p.Want([]byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2})
			if i > 0 && time.Since(start) != time.Second/24 {
				t.Fatalf("pull %d interval %v", i, time.Since(start))
			}
		}
		if status := s.VideoStatus(); !status.SupportsContinuous || status.Continuous || status.Interval != time.Second/24 || status.Requested != prefs.InitialQuality() {
			t.Fatalf("invalid initial policy %+v", status)
		}
	})
}

func TestVideoContinuousUpdates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		p.Send([]byte{150})
		synctest.Wait()
		if status := s.VideoStatus(); !status.SupportsContinuous || status.Continuous {
			t.Fatal("subscription must wait for the first update")
		}
		p.Send(videoPixel())
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Send(videoPixel())
		synctest.Wait()
		if status := s.VideoStatus(); !status.Continuous || !status.CanPush || status.Bytes != 40 {
			t.Fatal("push mode did not deliver both frames", status)
		}
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 3, 255, 255, 255, 33})
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 4, 0, 3}) // Replace subscribed area.
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 3})   // New desktop has no valid base.

		s.SetVideoPolicy(display.DataSaver.Quality(), false)
		p.wantQuality(display.DataSaver.Quality(), false)
		p.Want([]byte{150, 0, 0, 0, 0, 0, 0, 4, 0, 3})
		pull := []byte{3, 1, 0, 0, 0, 0, 0, 4, 0, 3}
		p.Want(pull)
		p.Send(videoPixel())
		p.Want(pull)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		synctest.Wait()
		if status := s.VideoStatus(); status.Continuous || status.CanPush {
			t.Fatal("resubscribed before the server acknowledged disable")
		}
		p.Send([]byte{150}) // Late acknowledgement releases the new subscription.
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 4, 0, 3})
		p.Send([]byte{150}) // Unsolicited stop must return to pull mode.
		p.Want(pull)
		p.Send([]byte{150})
		synctest.Wait()
		s.Key('a', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})
		p.Send(videoPixel())
		p.Want(pull)
		if status := s.VideoStatus(); status.Continuous || status.CanPush || !status.SupportsContinuous {
			t.Fatal("unexpected stop lost capability or restarted push mode", status)
		}
	})
}

func TestVideoFenceSameTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{ViewOnly: true}, 8, false, nil)
		p.Send([]byte{248, 0, 0, 0, 0, 0, 0, 0, 0})
		p.Want([]byte{248, 0, 0, 0, 128, 0, 0, 0, 16})
		token := p.ReadN(16)
		if st := s.VideoStatus(); !st.SupportsFence || st.HasFenceRTT {
			t.Fatal("pending probe should not count as a sample", st)
		}
		p.Send(append([]byte{248, 0, 0, 0, 0, 0, 0, 0, 16}, token...))
		synctest.Wait()
		if st := s.VideoStatus(); !st.HasFenceRTT || st.FenceRTT != 0 {
			t.Fatal("lost same-tick reply", st)
		}
	})
}

func TestVideoFenceAndRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{ViewOnly: true}, 8, false, nil)
		p.Send([]byte{248, 0, 0, 0, 128, 0, 0, 0, 1, 0})
		p.Want([]byte{248, 0, 0, 0, 0, 0, 0, 0, 1, 0})
		p.Want([]byte{248, 0, 0, 0, 128, 0, 0, 0, 16})
		token := p.ReadN(16)
		time.Sleep(23 * time.Millisecond)
		p.Send(append([]byte{248, 0, 0, 0, 0, 0, 0, 0, 16}, token...))
		synctest.Wait()
		if st := s.VideoStatus(); !st.SupportsFence || !st.HasFenceRTT || st.FenceRTT != 23*time.Millisecond {
			t.Fatal("missing protocol RTT sample", st)
		}
		s.SetFrameInterval(time.Second)
		p.Send(append([]byte{150}, videoPixel()...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		start := time.Now()
		p.Send([]byte{248, 0, 0, 0, 128, 0, 0, 1, 1, 1})
		p.Send(videoPixel()) // Hold the writer in ReplyFence while receiving pixels.
		synctest.Wait()
		if s.VideoStatus().Bytes != 40 {
			t.Fatal("pending Fence reply blocked incoming frames")
		}
		p.Want([]byte{248, 0, 0, 0, 0, 0, 0, 1, 1, 1})
		done := make(chan error, 1)
		go func() { done <- s.Refresh() }()
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
		if err := <-done; err != nil || time.Since(start) != 0 || !s.VideoStatus().Continuous {
			t.Fatal("Fence or manual refresh delayed or interrupted push mode", err)
		}
		// Even without outgoing input or pull requests, an active stream
		// should keep its RTT sample current.
		p.SetDeadline(time.Now().Add(10 * time.Second))
		time.Sleep(5 * time.Second)
		p.Send(videoPixel())
		p.Want([]byte{248, 0, 0, 0, 128, 0, 0, 0, 16})
		token = p.ReadN(16)
		time.Sleep(9 * time.Millisecond)
		p.Send(append([]byte{248, 0, 0, 0, 0, 0, 0, 0, 16}, token...))
		synctest.Wait()
		if got := s.VideoStatus().FenceRTT; got != 9*time.Millisecond {
			t.Fatal("stale protocol RTT", got)
		}
	})
}

func TestVideoRestoreLossless(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, true, nil)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), true)
		p.Send(append([]byte{150}, videoPixel()...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		lossless := display.HighDefinition.Quality()
		s.SetVideoPolicy(lossless, true)
		p.wantQuality(lossless, true)
		synctest.Wait()
		if st := s.VideoStatus(); st.Requested != rfb.EncodingQuality(lossless) || !st.Continuous {
			t.Fatal("unexpected lossless status", st)
		}
		s.SetVideoPolicy(lossless, true)
		s.Key('a', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'}) // Raw only. No repair.
	})
}

func TestVideoAutoH264(t *testing.T) {
	for _, tc := range []struct {
		name string
		code byte
	}{{"supported", 50}, {"unsupported", 16}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				prefs := display.Preferences{Quality: display.Auto}
				s, p := modernSession(t, Options{Display: prefs}, 8, false, nil)
				size := image.Pt(s.Size())
				if st := s.VideoStatus(); st.Preferred != "Tight" || st.H264Known || st.CanTryH264(size) != h264.Available() {
					t.Fatal("unexpected automatic startup", st)
				}
				// ContinuousUpdates and a LibVNCServer SupportedEncodings list.
				p.Send([]byte{150, 0, 0, 0, 1, 0, 0, 0, 0, 0, 8, 0, 2, 255, 254, 0, 2, 0, 0, 0, 7, 0, 0, 0, tc.code})
				p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
				st := s.VideoStatus()
				if !st.H264Known || st.H264Supported != (tc.code == 50) || st.CanTryH264(size) != (tc.code == 50 && h264.Available()) ||
					st.CanTryH264(image.Pt(8193, 1)) || st.CanTryH264(image.Pt(8192, 4096)) {
					t.Fatal("unexpected video eligibility", st)
				}
				if !st.CanTryH264(size) {
					return
				}

				// Feed the controller actual damage and costs for two seconds
				// of full-screen Tight fills, then accept its video preference.
				controller, now := prefs.Controller(), time.Now()
				var moving display.Quality
				for i := range 11 {
					p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 0, 0, 0, 7, 0x80, byte(i), 0, 0})
					synctest.Wait()
					dirty, cost := s.TakeFrameUpdates()
					pixels, area := (display.Viewport{}).Motion(size, dirty)
					moving = controller.Observe(now, display.QualitySample{
						Bytes: cost.Bytes, Updates: cost.Updates, Areas: cost.Areas, Pixels: pixels, DesktopPixels: area,
						CanH264: s.VideoStatus().CanTryH264(size),
					})
					now = now.Add(200 * time.Millisecond)
				}
				if moving.Preferred != video.H264 {
					t.Fatal("motion did not select H.264", moving)
				}
				s.SetVideoPolicy(moving, true)
				p.wantQuality(moving, false)
				p.Send(videoH264())
				synctest.Wait()
				if _, cost := s.TakeFrameUpdates(); cost.Areas[video.H264] != 1 {
					t.Fatal("missing decoded H.264 pixel", cost)
				}
				s.SetVideoPolicy(controller.Idle(now.Add(display.QualityIdle)), true)
				p.wantQuality(prefs.InitialQuality(), false)
				p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1}) // Repair only the video pixel.
				p.Send(videoPixel())
				synctest.Wait()
				if _, cost := s.TakeFrameUpdates(); cost.Areas[video.Raw] != 1 || s.VideoStatus().Preferred != "Tight" {
					t.Fatal("missing lossless repair", cost)
				}
			})
		})
	}
}

func TestVideoH264FallbackDuringDownload(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	// A 32x16 red yuv444p IDR from libx264. The AVC decoder accepts the
	// stream but our pixel converter supports only 4:2:0 AVC.
	avc, err := hex.DecodeString("00000167f4100a91972ec044000003000400000300ca1000000168ce0f19200000016588843a24500010c78a000207b1400043ca4f80")
	if err != nil {
		t.Fatal(err)
	}
	packet := binary.BigEndian.AppendUint32(videoH264()[:16], uint32(len(avc)))
	packet = append(binary.BigEndian.AppendUint32(packet, 1), avc...)
	checkVideoDownloadFallback(t, packet, 2)
}

func TestVideoH264ResizeDuringDownload(t *testing.T) {
	t.Run("oversized at login", checkDeferredVideoDownload)
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	// DesktopSize grows beyond the AVC width limit. Keep this test's
	// framebuffer small while exercising the same policy as three 4K heads.
	checkVideoDownloadFallback(t, []byte{0, 0, 0, 1, 0, 0, 0, 0, 0x20, 1, 0, 2, 255, 255, 255, 33}, 8193)
}

func checkDeferredVideoDownload(t *testing.T) {
	for _, stage := range []string{"before first frame", "after first frame", "changed preference"} {
		t.Run(stage, func(t *testing.T) {
			prefs := display.Preferences{Encoding: "h264"}
			s, p, enc := modernSessionAtWidth(t, Options{Files: true, Display: prefs}, 8, true, nil, 8193)
			if st := s.VideoStatus(); slices.Contains(enc, 50) || st.H264Disabled || st.Preferred != "Tight" {
				t.Fatal("unexpected initial video advertisement or permanent fallback", enc, st)
			}
			if stage != "before first frame" {
				p.Send(videoPixel())
				p.Want([]byte{3, 1, 0, 0, 0, 0, 0x20, 1, 0, 2})
			}
			if stage == "changed preference" {
				prefs.Encoding = "raw"
				s.SetVideoPolicy(prefs.InitialQuality(), false)
				p.Want([]byte{2, 0})
				ids := p.ReadN(4 * int(binary.BigEndian.Uint16(p.ReadN(2))))
				if binary.BigEndian.Uint32(ids) != 0 {
					t.Fatal("did not select Raw")
				}
			}
			dst := filepath.Join(t.TempDir(), "out")
			done := make(chan error, 1)
			go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
			beginDownload(t, p.Peer, 4)
			p.FT(uvft.Block, 0, 0, "ab")
			p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 2, 255, 255, 255, 33})
			want := "Tight"
			if prefs.Encoding == "raw" {
				want = "Raw"
			} else if h264.Available() {
				p.wantQuality(prefs.InitialQuality(), true)
				want = "H.264"
			}
			p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 2})
			if st := s.VideoStatus(); st.H264Disabled || st.Preferred != want {
				t.Fatalf("after shrink got %s, want %s", st.Preferred, want)
			}
			p.FT(uvft.Block, 0, 0, "cd")
			p.FT(uvft.End, 0, 0, "")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != "abcd" {
				t.Fatal("download interrupted by resize", got, err)
			}
		})
	}
}

func checkVideoDownloadFallback(t *testing.T, packet []byte, width uint16) {
	t.Helper()
	s, p := modernSession(t, Options{Files: true, Display: display.Preferences{Quality: display.Auto}}, 8, true, nil)
	p.Send([]byte{150, 0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 1, 255, 254, 0, 2, 0, 0, 0, 50})
	push := []byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2}
	p.Want(push)
	q := display.Smooth.Quality()
	q.Preferred = video.H264
	s.SetVideoPolicy(q, true)
	p.wantQuality(q, true)

	dst := filepath.Join(t.TempDir(), "out")
	done := make(chan error, 1)
	go func() { done <- s.Download(t.Context(), "/a", dst, nil) }()
	beginDownload(t, p.Peer, 4)
	p.FT(uvft.Block, 0, 0, "ab")
	p.Send(packet)
	p.wantQuality(display.Smooth.Quality(), true)
	binary.BigEndian.PutUint16(push[6:], width)
	p.Want(push)
	p.Want(append([]byte{3, 0}, push[2:]...))
	if st := s.VideoStatus(); !st.H264Disabled || !st.H264Supported || st.CanTryH264(image.Pt(2, 2)) || st.Preferred != "Tight" {
		t.Fatal("server capability and local eligibility should be independent", st)
	}
	inFlight := videoH264()
	binary.BigEndian.PutUint16(inFlight[8:], width)
	p.Send(inFlight) // Must not trigger another refresh or lose file framing.
	p.FT(uvft.Block, 0, 0, "cd")
	p.FT(uvft.End, 0, 0, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "abcd" || !s.FilesAvailable() {
		t.Fatal("download did not survive the codec change", got, err)
	}
	p.Send(videoPixel())
	// A resize notification may precede the replacement pixel.
	deadline := time.After(time.Second)
	var cost UpdateCost
	for cost.Updates == 0 {
		select {
		case <-s.Frames():
			_, cost = s.TakeFrameUpdates()
		case <-deadline:
			t.Fatal("missing replacement frame")
		}
	}
	if cost.Updates != 1 || cost.Areas[video.Raw] != 1 {
		t.Fatal("discarded video reported as damage", cost)
	}
	q.Compression++
	s.SetVideoPolicy(q, true) // A stale controller sample still requests H.264.
	q.Preferred = video.Default
	p.wantQuality(q, true)
	s.Key('a', true)
	p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'a'})
}

func TestVideoRepairH264Fallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode display.Mode
	}{{"manual", display.Smooth}, {"idle", display.Auto}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				prefs := display.Preferences{Quality: tc.mode, Encoding: "h264"}
				s, p := modernSession(t, Options{Display: prefs}, 8, false, nil)
				q, now := prefs.Controller(), time.Now()
				if tc.mode == display.Auto {
					// Two busy one-second windows put Auto into smooth mode.
					var moving display.Quality
					for range 21 {
						moving = q.Observe(now, display.QualitySample{Pixels: 500000, DesktopPixels: 500000, Work: 30 * time.Millisecond})
						now = now.Add(100 * time.Millisecond)
					}
					if moving.JPEG < 0 {
						t.Fatal("expected Auto to enable JPEG during motion")
					}
					s.SetVideoPolicy(moving, true)
					p.wantQuality(moving, false)
				}
				// The server ignores H.264 and stops sending updates after this JPEG.
				p.Send(append([]byte{150}, videoJPEG(t)...))
				p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
				synctest.Wait()
				prefs.Quality = display.HighDefinition
				restore := prefs.InitialQuality()
				if tc.mode == display.Auto {
					restore = q.Idle(now.Add(display.QualityIdle))
					if restore != prefs.InitialQuality() {
						t.Fatal("expected Auto to return to HD while retaining H.264")
					}
				}
				s.SetVideoPolicy(restore, true)
				p.wantQuality(restore, false)
				p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 1})
			})
		})
	}
}

func TestVideoRepairMixedH264(t *testing.T) {
	if !h264.Available() {
		t.Skip("local FFmpeg not available")
	}
	synctest.Test(t, func(t *testing.T) {
		prefs := display.Preferences{Quality: display.Smooth, Encoding: "h264"}
		s, p := modernSession(t, Options{Display: prefs}, 8, false, nil)
		p.Send(append([]byte{150}, videoJPEG(t)...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		// The latest frame is H.264 at (0, 0). The JPEG at (1, 0) remains.
		frame := videoH264()
		p.Send(frame)
		synctest.Wait()
		prefs.Quality = display.HighDefinition
		s.SetVideoPolicy(prefs.InitialQuality(), true)
		p.wantQuality(prefs.InitialQuality(), false)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 1})

		// Replace the JPEG with video. Only leaving H.264 should repair video.
		frame[5] = 1
		p.Send(frame)
		synctest.Wait()
		for _, mode := range []display.Mode{display.Smooth, display.HighDefinition} {
			prefs.Quality = mode
			s.SetVideoPolicy(prefs.InitialQuality(), true)
			p.wantQuality(prefs.InitialQuality(), false)
		}
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 2, 0, 1})
	})
}

func TestVideoRepairInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		msg := videoJPEG(t)
		p.Send(append([]byte{150}, msg[:17]...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		// Only the header had arrived when the mode changed. Finish the
		// JPEG, then copy the affected pixel while the repair is in flight.
		p.Send(msg[17:])
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 1})
		p.Send(msg) // Repeated JPEG in the same area must not loop.
		p.Send([]byte{0, 0, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0})
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 2})
		p.Send([]byte{0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 2, 0, 0, 0, 7, 0x80, 1, 2, 3})
		synctest.Wait()
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		s.Key('x', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'x'}) // Both pixels have been restored.
	})
}

func TestVideoRepairIgnoresRepeatedLossyReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		p.Send(append([]byte{150}, videoJPEG(t)...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		synctest.Wait()
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		// This peer redraws the requested pixel losslessly, but always
		// paints the other pixel using JPEG in the same update.
		x := byte(1)
		for i := range maxLosslessRepairs + 4 {
			if i < maxLosslessRepairs {
				p.Want([]byte{3, 0, 0, x, 0, 0, 0, 1, 0, 1})
			}
			raw, lossy := videoPixel(), videoJPEG(t)
			raw[3], raw[5] = 2, x
			x ^= 1
			lossy[5] = x
			p.Send(append(raw, lossy[4:]...))
			synctest.Wait()
		}
		s.Key('z', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'z'})
		// A new lossy-to-lossless transition permits repairs again.
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		p.Want([]byte{3, 0, 0, x, 0, 0, 0, 1, 0, 1})
	})
}

func TestVideoRepairReplacesDeferredPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		s.SetFrameInterval(time.Second)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		pull := []byte{3, 1, 0, 0, 0, 0, 0, 2, 0, 2}
		p.Send(videoPixel())
		p.Want(pull)
		p.Send(videoJPEG(t))
		synctest.Wait()
		start := time.Now()
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		p.Want([]byte{3, 0, 0, 1, 0, 0, 0, 1, 0, 1})
		if time.Since(start) != 0 {
			t.Fatal("repair waited for the next incremental request")
		}
		restored := videoPixel()
		restored[5] = 1
		p.Send(restored)
		p.Want(pull) // Resume incremental updates on the entire screen.
		if time.Since(start) != time.Second {
			t.Fatal("extra pull or repair disrupted pacing")
		}
	})
}

func TestVideoRepairResizeAndManualRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p := modernSession(t, Options{}, 8, false, nil)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false)
		p.Send(append([]byte{150}, videoJPEG(t)...))
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 2, 0, 2})
		p.Send([]byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 3, 255, 255, 255, 33})
		p.Want([]byte{150, 1, 0, 0, 0, 0, 0, 4, 0, 3})
		full := []byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 3}
		p.Want(full)
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		p.wantQuality(display.HighDefinition.Quality(), false)
		s.SetVideoPolicy(display.Smooth.Quality(), true)
		p.wantQuality(display.Smooth.Quality(), false) // No old JPEG on new desktop.
		p.Send(videoJPEG(t))
		synctest.Wait()
		// Force a manual refresh and mode change into the same writer batch.
		s.dispatch.Lock()
		s.queueUpdate(true)
		s.SetVideoPolicy(display.HighDefinition.Quality(), true)
		s.dispatch.Unlock()
		p.wantQuality(display.HighDefinition.Quality(), false)
		p.Want(full)
		s.Key('y', true)
		p.Want([]byte{4, 1, 0, 0, 0, 0, 0, 'y'})
	})
}
