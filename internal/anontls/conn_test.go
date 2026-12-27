package anontls

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

func TestUnavailableMessage(t *testing.T) {
	detail := unavailable("GnuTLS 初始化失败")
	err := fmt.Errorf("private path: %w", detail)
	if !errors.Is(err, ErrUnavailable) || UnavailableMessage(err) != detail.Error() {
		t.Fatalf("lost runtime error or exposed wrapper: %q", UnavailableMessage(err))
	}
	err = fmt.Errorf("private path: %w", ErrUnavailable)
	if got := UnavailableMessage(err); got != ErrUnavailable.Error() {
		t.Fatalf("exposed wrapper: %q", got)
	}
}

// Native libraries are optional for developer tests. Packaging CI runs the
// test executable alongside the actual shipped DLLs and requires a handshake.
func runtimeUnavailable(t *testing.T, err error) {
	t.Helper()
	if os.Getenv("FERRY_REQUIRE_GNUTLS") == "1" {
		t.Fatal(err)
	}
	t.Skip(err)
}

// Exercise the real callback ABI and native record layer without a network
// listener. Server credentials have a different allocator from the client.
func echoPeer(t *testing.T, raw net.Conn) *Conn {
	t.Helper()
	client, err := open()
	if err != nil {
		runtimeUnavailable(t, err)
	}
	lookup, err := load()
	if err != nil {
		t.Fatal(err)
	}
	g := *client
	for name, dst := range map[string]any{
		"gnutls_anon_allocate_server_credentials": &g.allocate,
		"gnutls_anon_free_server_credentials":     &g.free,
	} {
		sym, err := lookup(name)
		if err != nil {
			runtimeUnavailable(t, err)
		}
		purego.RegisterFunc(dst, sym)
	}
	check := func(rc int32) {
		t.Helper()
		if rc < 0 {
			t.Fatal(g.strerror(rc))
		}
	}
	c := &Conn{Conn: raw, g: &g}
	check(g.init(&c.session, 1)) // GNUTLS_SERVER
	t.Cleanup(func() { c.Close() })
	s := c.session
	sessions.Store(s, c)
	g.transport(s, s)
	g.setPush(s, g.push)
	g.setPull(s, g.pull)
	g.setErrno(s, g.errno)
	check(g.priority(s, "NORMAL:-VERS-ALL:+VERS-TLS1.2:-KX-ALL:+ANON-ECDH", 0))
	check(g.allocate(&c.creds))
	check(g.credentials(s, 2, c.creds))
	return c
}

func TestAnonymousRecords(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	deadline := time.Now().Add(5 * time.Second)
	a.SetDeadline(deadline)
	b.SetDeadline(deadline)
	server := echoPeer(t, b)
	payload := bytes.Repeat([]byte("FerryVNC"), 8193)
	done := make(chan error, 1)
	go func() {
		if rc := server.g.handshake(server.session); rc < 0 {
			done <- errors.New(server.g.strerror(rc))
			return
		}
		buf := make([]byte, len(payload))
		_, err := io.ReadFull(server, buf)
		if err == nil {
			_, err = server.Write(buf)
		}
		done <- err
	}()
	c, err := Client(a)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Write(payload); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(payload))
	if _, err = io.ReadFull(c, reply); err != nil || !bytes.Equal(reply, payload) {
		t.Fatal("record round trip", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	key := c.session
	go func() { _, err := c.Read(reply); done <- err }()
	c.Close()
	if err := <-done; err == nil {
		t.Fatal("read continued after close")
	}
	if _, ok := sessions.Load(key); ok {
		t.Fatal("callback state retained after close")
	}
	if _, err := c.Write(payload); !errors.Is(err, net.ErrClosed) {
		t.Fatal("write after close", err)
	}
}

func TestFailedHandshakeReleasesCallbacks(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	b.Close()
	if _, err := Client(a); err == nil {
		t.Fatal("handshake on closed stream succeeded")
	} else if errors.Is(err, ErrUnavailable) {
		runtimeUnavailable(t, err)
	}
	sessions.Range(func(_, value any) bool {
		if value.(*Conn).Conn == a {
			t.Error("retained failed session")
		}
		return true
	})
}
