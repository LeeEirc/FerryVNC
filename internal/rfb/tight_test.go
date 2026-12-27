package rfb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/testpeer"
)

func tightList(records ...string) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(records)))
	for _, record := range records {
		b = append(b, record...)
	}
	return b
}

const (
	tightTunnel = "\x00\x00\x00\x00TGHTNOTUNNEL"
	tightNone   = "\x00\x00\x00\x01STDVNOAUTH__"
	tightVNC    = "\x00\x00\x00\x02STDVVNCAUTH_"
	tightUnix   = "\x00\x00\x00\x81TGHTULGNAUTH"
)

func TestTightVNCAuth(t *testing.T) {
	// A Tight auth code can collide with an unrelated RFB security type.
	// The password resolver must see the negotiated inner VNC method.
	want := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 2, Tight: true}
	for _, mode := range []AuthMode{AuthAuto, AuthTight, AuthVNC} {
		cfg := &Config{Auth: mode, Password: func(n Negotiation) (string, error) {
			if n != want {
				t.Errorf("password requested for %+v", n)
			}
			return vectorPassword(n)
		}}
		h := &handshake{version: 8, minor: 8, cfg: cfg}
		server, done := runAuth(t, h)
		authStep(t, server, []byte{1, 16}, []byte{16})
		authStep(t, server, tightList(tightTunnel), []byte{0, 0, 0, 0})
		authStep(t, server, tightList(tightUnix, tightNone, tightVNC), []byte{0, 0, 0, 2})
		checkVNCVector(t, server)
		authStep(t, server, make([]byte, 4), nil)
		if err := <-done; err != nil || h.negotiated != want || !slices.Equal(h.diag.Tight, []uint32{129, 1, 2}) {
			t.Fatalf("mode %q negotiated %+v, offers %v, error %v", mode, h.negotiated, h.diag.Tight, err)
		}
	}
}

func TestTightNone(t *testing.T) {
	for _, version := range []int{7, 8} {
		for _, explicit := range []bool{false, true} {
			h := &handshake{version: version, minor: version}
			server, done := runAuth(t, h)
			authStep(t, server, []byte{1, 16}, []byte{16})
			authStep(t, server, tightList(), nil)
			if explicit {
				authStep(t, server, tightList(tightNone), []byte{0, 0, 0, 1})
			} else {
				authStep(t, server, tightList(), nil)
			}
			if version == 8 {
				authStep(t, server, make([]byte, 4), nil)
			}
			if err := <-done; err != nil || !h.negotiated.Tight || h.negotiated.SecurityType != 1 {
				t.Fatalf("3.%d explicit=%v: %+v, %v", version, explicit, h.negotiated, err)
			}
		}
	}
}

func TestTightReject(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		data []byte
		want error
	}{
		{"strict TLS", Config{RequireTLS: true}, nil, ErrSecurity},
		{"pinned TLS", Config{CertificatePin: &[32]byte{}}, nil, ErrSecurity},
		{"wrong tunnel", Config{}, tightList("\x00\x00\x00\x00BAD!NOTUNNEL"), ErrSecurity},
		{"Unix login", Config{}, append(tightList(), tightList(tightUnix)...), ErrSecurity},
		{"wrong signature", Config{}, append(tightList(), tightList("\x00\x00\x00\x02STDVVNCAUTHX")...), ErrSecurity},
		{"forced VNC and no auth", Config{Auth: AuthVNC}, make([]byte, 8), ErrSecurity},
		{"forced VNC and None", Config{Auth: AuthVNC}, append(tightList(), tightList(tightNone)...), ErrSecurity},
		{"too many tunnels", Config{}, []byte{255, 255, 255, 255}, ErrProtocol},
		{"too many methods", Config{}, []byte{0, 0, 0, 0, 255, 255, 255, 255}, ErrProtocol},
		{"truncated method", Config{}, []byte{0, 0, 0, 0, 0, 0, 0, 1, 0}, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, done := runAuth(t, &handshake{version: 8, minor: 8, cfg: &tc.cfg})
			authStep(t, server, []byte{1, 16}, nil)
			if len(tc.data) != 0 {
				authStep(t, server, nil, []byte{16})
				authStep(t, server, tc.data, nil)
			}
			server.Close()
			if err := <-done; !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestTightMethodMismatch(t *testing.T) {
	// Even an identical VNC challenge must not reuse a direct VNC login
	// on a channel which instead negotiated Tight's VNC sub-method.
	expected := Negotiation{AdvertisedMajor: 3, AdvertisedMinor: 8, Minor: 8, SecurityType: 2}
	h := &handshake{version: 8, minor: 8, cfg: &Config{Match: &expected, Password: vectorPassword}}
	server, done := runAuth(t, h)
	authStep(t, server, []byte{1, 16}, []byte{16})
	authStep(t, server, append(tightList(), tightList(tightVNC)...), []byte{0, 0, 0, 2})
	server.Close()
	if err := <-done; !errors.Is(err, ErrSecurity) {
		t.Fatalf("accepted a different authentication wrapper: %v", err)
	}
}

func TestTightServerInit(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(5 * time.Second))
	p := testpeer.New(t, server)
	done := make(chan error, 1)
	var c *Conn
	go func() {
		var err error
		c, err = NewConn(t.Context(), client, &Config{Auth: AuthTight})
		done <- err
	}()
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{3, 1, 2, 16})
	p.Want([]byte{16})
	p.Send(make([]byte, 12)) // No tunnels, no authentication, SecurityResult.
	p.Want([]byte{1})
	init := make([]byte, 24)
	init[1], init[3], init[23] = 4, 3, 2
	init = append(init, 'V', 'M', 0, 1, 0, 2, 0, 3, 0, 0)
	p.Send(append(init, bytes.Repeat([]byte{0xff}, 6*16)...))
	p.ReadN(20) // SetPixelFormat
	p.ReadN(int(binary.BigEndian.Uint16(p.ReadN(4)[2:])) * 4)
	p.Want([]byte{3, 0, 0, 0, 0, 0, 0, 4, 0, 3})
	if err := <-done; err != nil || !c.Negotiated().Tight || c.Name() != "VM" {
		t.Fatalf("Tight ServerInit: %v", err)
	}
}

func TestTightServerInitBounds(t *testing.T) {
	// Summing in 16 bits would overflow to zero.
	if _, err := readTightCapabilities(bytes.NewReader([]byte{255, 255, 0, 1, 0, 0, 0, 0})); !errors.Is(err, ErrProtocol) {
		t.Fatalf("oversized capabilities: %v", err)
	}
	for _, b := range [][]byte{
		{0, 0, 0, 0, 0, 0, 0},
		{0, 0, 0, 0, 0, 1, 0, 0, 1},
	} {
		if _, err := readTightCapabilities(bytes.NewReader(b)); err == nil {
			t.Fatalf("accepted invalid Tight ServerInit extension %x", b)
		}
	}
}
