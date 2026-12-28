package webvnc

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBinaryStream(t *testing.T) {
	data := bytes.Repeat([]byte("RFB"), 35000)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/desk%2Fa?route=123" || r.Header.Get("Sec-WebSocket-Protocol") != "binary" {
			t.Error("unexpected upgrade request")
		}
		up := websocket.Upgrader{Subprotocols: []string{"binary"}, WriteBufferSize: 128}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		c.WriteMessage(websocket.BinaryMessage, nil)
		c.WriteMessage(websocket.BinaryMessage, data[:2])
		c.WriteMessage(websocket.BinaryMessage, data[2:])
		typ, b, err := c.ReadMessage()
		if err != nil || typ != websocket.BinaryMessage || !bytes.Equal(data, b) {
			t.Error("client binary message", err)
		}
		c.WriteMessage(websocket.TextMessage, []byte("not RFB"))
	})
	srv := httptest.NewTLSServer(handler)
	defer srv.Close()
	ep := Endpoint{Transport: "wss", Path: "/desk%2Fa", Query: "route=123"}
	addr := srv.Listener.Addr().String()
	if _, err := ep.Dial(t.Context(), addr, nil, nil, nil); !errors.Is(err, ErrCertificate) {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	dialed := false
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = true
		if address != addr {
			t.Fatalf("incorrect proxy target %q", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	ctx, cancel := context.WithCancel(t.Context())
	c, err := ep.Dial(ctx, addr, dial, &tls.Config{RootCAs: pool}, nil)
	cancel()
	if err != nil || !dialed {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	got := make([]byte, len(data))
	if _, err = io.ReadFull(c, got); err != nil || !bytes.Equal(got, data) {
		t.Fatal("fragmented stream", err)
	}
	if _, err = c.Write(data); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Read(got); !errors.Is(err, ErrBinary) {
		t.Fatal("expected text rejection", err)
	}
}

func TestUpgradeFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/start" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer srv.Close()
	ep := Endpoint{Transport: "ws", Path: "/start", Query: "route=private"}
	_, err := ep.Dial(t.Context(), srv.Listener.Addr().String(), nil, nil, nil)
	if !errors.Is(err, ErrHandshake) || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "302") {
		t.Fatal(err)
	}
}

func TestCancelDuringUpgrade(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	start := time.Now()
	_, err := (Endpoint{Transport: "ws"}).Dial(ctx, srv.Listener.Addr().String(), nil, nil, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Fatal("cancel failed", err)
	}
}
