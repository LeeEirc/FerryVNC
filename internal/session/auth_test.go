package session

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func TestUsernamePromptOnDesktopOnly(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(5 * time.Second)
	ln.(*net.TCPListener).SetDeadline(deadline)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	var prompts string
	opt := Options{
		Files: true, SeparateDownloads: true, RequireTLS: true, TLS: &tls.Config{RootCAs: roots},
		PromptUsername: func(context.Context) (string, error) {
			prompts += "user"
			return "demo", nil
		},
		SavedPassword: func(rfb.Negotiation) (string, error) {
			t.Error("requested a stored password after entering a different account")
			return "", context.Canceled
		},
		PromptPassword: func(context.Context, error) (string, error) {
			prompts += "pass"
			return "test", nil
		},
	}
	var live *Session
	done := make(chan error, 1)
	go func() {
		var err error
		live, err = Dial(ctx, ln.Addr().String(), opt)
		done <- err
	}()
	for i := range 2 {
		socket, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		socket.SetDeadline(deadline)
		p := testpeer.New(t, socket)
		p.Send([]byte("RFB 003.008\n"))
		p.Want([]byte("RFB 003.008\n"))
		p.Send([]byte{1, 17})
		p.Want([]byte{17})
		p.Send([]byte{255, 255, 255, 255, 1, 19}) // UltraVNC AuthContinue, VeNCrypt
		p.Want([]byte{19})
		p.Send([]byte{0, 2})
		p.Want([]byte{0, 2})
		p.Send([]byte{0, 1, 0, 0, 1, 6}) // X509Plain
		p.Want([]byte{0, 0, 1, 6})
		p.Send([]byte{1})
		p = testpeer.New(t, tls.Server(socket, fixture.TLS))
		p.Want(append([]byte{0, 0, 0, 4, 0, 0, 0, 4}, "demotest"...))
		p.Send(make([]byte, 4))
		p.Want([]byte{1})
		p.Send(append([]byte{0, 2, 0, 2}, make([]byte, 20)...))
		if i == 0 {
			p.ReadN(20)
			p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
			p.ReadN(10)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if err := live.WaitForDownloads(ctx); err != nil {
		t.Fatal(err)
	}
	if live.DownloadFallback() || prompts != "userpass" {
		t.Fatalf("download fallback %v, prompts %q", live.DownloadFallback(), prompts)
	}
}

func TestSavedPasswordLookupFailure(t *testing.T) {
	for _, mode := range []string{"noninteractive", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			deadline := time.Now().Add(4 * time.Second)
			server.SetDeadline(deadline)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			missing := errors.New("saved password unavailable")
			opt := Options{
				Dial:          func(context.Context, string, string) (net.Conn, error) { return client, nil },
				SavedPassword: func(rfb.Negotiation) (string, error) { return "", missing },
			}
			want := missing
			if mode == "cancel" {
				want = context.Canceled
				opt.PromptPassword = func(ctx context.Context, reason error) (string, error) {
					if !errors.Is(reason, missing) {
						t.Errorf("unexpected prompt reason %v", reason)
					}
					cancel()
					return "", ctx.Err()
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := Dial(ctx, "unused:5900", opt)
				done <- err
			}()
			p := testpeer.New(t, server)
			p.Send([]byte("RFB 003.008\n"))
			p.Want([]byte("RFB 003.008\n"))
			p.Send([]byte{1, 2})
			p.Want([]byte{2})
			p.Send(make([]byte, 16))
			if err := <-done; !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}

func TestUsernamePromptCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	server.SetDeadline(time.Now().Add(5 * time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waiting := make(chan struct{})
	opt := Options{
		Dial:              func(context.Context, string, string) (net.Conn, error) { return client, nil },
		Auth:              rfb.AuthMSLogon,
		ConfirmUnverified: func(context.Context, rfb.Negotiation) error { return nil },
		PromptUsername: func(ctx context.Context) (string, error) {
			close(waiting)
			<-ctx.Done()
			return "", ctx.Err()
		},
		PromptPassword: func(context.Context, error) (string, error) {
			t.Error("requested a password after cancellation")
			return "", context.Canceled
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, "unused:5900", opt)
		done <- err
	}()
	p := testpeer.New(t, server)
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{1, 119})
	p.Want([]byte{119})
	select {
	case <-waiting:
		cancel()
	case err := <-done:
		t.Fatalf("stopped before prompting: %v", err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
